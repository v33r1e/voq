#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

CHANNEL="prod"
SUFFIX=""
NOGUI=false
USE_DOCKER=false
TARGET_ARCH=""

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
        --docker)
            USE_DOCKER=true
            shift
            ;;
        --arch)
            TARGET_ARCH="${2:-}"
            shift 2
            ;;
        -h|--help)
            cat <<USAGE
Usage: ./build_linux.sh [options]
Options:
  --test            Build test channel (_test suffix)
  --docker          Build full Linux GUI inside Docker (scripts/Dockerfile.linux-gui)
  --arch <arch>     Target arch for --docker builds: amd64 or arm64 (default: host arch)
  --nogui           Optional TUI-only build (-tags nogui; no WebKitGTK GUI)
USAGE
            exit 0
            ;;
        *)
            echo "Unknown option: $1" >&2
            exit 1
            ;;
    esac
done

mkdir -p "${ROOT_DIR}/go/pkg/gui/web/sounds" "${ROOT_DIR}/sounds"
MUSIC_FILE=$(find "${ROOT_DIR}/music" "${ROOT_DIR}/sounds" -type f -name "*.mp3" 2>/dev/null | head -n 1 || true)
if [[ -n "${MUSIC_FILE}" && -f "${MUSIC_FILE}" ]]; then
    echo "Embedding MP3 ringtone: ${MUSIC_FILE}"
    cp -f "${MUSIC_FILE}" "${ROOT_DIR}/go/pkg/gui/web/sounds/ringtone.mp3"
    cp -f "${MUSIC_FILE}" "${ROOT_DIR}/sounds/ringtone.mp3"
fi

unset SDKROOT
LDFLAGS="-s -w -X nostr_bbs/pkg/models.BuildChannel=${CHANNEL}"
LINUX_HARDEN_CFLAGS=""
LINUX_HARDEN_LDFLAGS=""
if [[ "${CHANNEL}" == "prod" ]]; then
    LINUX_HARDEN_CFLAGS="-fstack-protector-strong -D_FORTIFY_SOURCE=2"
    LINUX_HARDEN_LDFLAGS="-Wl,-z,relro,-z,now -Wl,-z,noexecstack"
fi

detect_arch() {
    case "$(uname -m)" in
        aarch64|arm64) echo "arm64" ;;
        x86_64|amd64)  echo "amd64" ;;
        *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;;
    esac
}

build_docker_gui() {
    local arch="$1"
    if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
        echo "Error: Docker daemon is not running." >&2
        exit 1
    fi

    local image_tag="voq-linux-gui:${arch}"
    local out_name="voq_linux_${arch}${SUFFIX}"

    echo "Preparing Docker image (${image_tag}, Ubuntu 22.04 + WebKitGTK + libopus + Go)..."
    docker build --platform "linux/${arch}" \
        -f "${ROOT_DIR}/scripts/Dockerfile.linux-gui" \
        -t "${image_tag}" \
        "${ROOT_DIR}/scripts"

    echo "Building ${out_name} [channel=${CHANNEL}] in Docker (linux/${arch}, full Desktop GUI)..."
    docker run --rm --platform "linux/${arch}" \
        -v "${ROOT_DIR}:/src" \
        -v "voq_go_mod_cache:/go/pkg/mod" \
        -v "voq_go_build_cache_${arch}:/root/.cache/go-build" \
        -e "CGO_ENABLED=1" \
        -e "GOOS=linux" \
        -e "GOARCH=${arch}" \
        -e "CGO_CFLAGS=-O2 ${LINUX_HARDEN_CFLAGS} -ffile-prefix-map=/src=. -ffile-prefix-map=/root=~" \
        -e "CGO_CXXFLAGS=-O2 ${LINUX_HARDEN_CFLAGS} -ffile-prefix-map=/src=. -ffile-prefix-map=/root=~" \
        -e "CGO_LDFLAGS=${LINUX_HARDEN_LDFLAGS}" \
        -w /src/go \
        "${image_tag}" \
        go build -trimpath -buildvcs=false -ldflags="${LDFLAGS}" -o "/src/${out_name}" ./cmd/nostr_golded

    chmod 0755 "${ROOT_DIR}/${out_name}"
    cp -f "${ROOT_DIR}/${out_name}" "${ROOT_DIR}/voq_linux${SUFFIX}"
    if [[ "${CHANNEL}" == "prod" && -x "${ROOT_DIR}/scripts/pack_installer.sh" ]]; then
        "${ROOT_DIR}/scripts/pack_installer.sh" linux "${ROOT_DIR}/${out_name}" "${ROOT_DIR}/voq-installer-linux-${arch}.sh"
    fi
}

if [[ "${USE_DOCKER}" == "true" ]]; then
    ARCH_TO_BUILD="${TARGET_ARCH:-$(detect_arch)}"
    build_docker_gui "${ARCH_TO_BUILD}"
    echo "Done! Linux artifacts (${CHANNEL}) built:"
    ls -lh "${ROOT_DIR}"/voq_linux* "${ROOT_DIR}"/voq-installer-linux* 2>/dev/null || true
    exit 0
fi

if [[ "$(uname -s)" != "Linux" ]]; then
    echo "Native Linux build must be run on Linux (or pass --docker to build inside Docker)." >&2
    exit 1
fi

NATIVE_ARCH="$(detect_arch)"
EXTRA_TAGS=()
if [[ "${NOGUI}" == "true" ]]; then
    echo "Building VOQ Linux ${NATIVE_ARCH} TUI-only [channel=${CHANNEL}]..."
    EXTRA_TAGS=(-tags nogui)
else
    echo "Building VOQ Linux ${NATIVE_ARCH} Desktop GUI [channel=${CHANNEL}] (CGO + WebKitGTK + malgo + libopus)..."
fi

(
    cd "${ROOT_DIR}/go"
    CGO_ENABLED=1 GOOS=linux GOARCH="${NATIVE_ARCH}" \
        CGO_CFLAGS="-O2 ${LINUX_HARDEN_CFLAGS} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~" \
        CGO_CXXFLAGS="-O2 ${LINUX_HARDEN_CFLAGS} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~" \
        CGO_LDFLAGS="${LINUX_HARDEN_LDFLAGS}" \
        go build -trimpath -buildvcs=false "${EXTRA_TAGS[@]}" -ldflags="${LDFLAGS}" \
        -o "${ROOT_DIR}/voq_linux_${NATIVE_ARCH}${SUFFIX}" ./cmd/nostr_golded
)

chmod 0755 "${ROOT_DIR}/voq_linux_${NATIVE_ARCH}${SUFFIX}"
cp -f "${ROOT_DIR}/voq_linux_${NATIVE_ARCH}${SUFFIX}" "${ROOT_DIR}/voq_linux${SUFFIX}"

if [[ "${CHANNEL}" == "prod" && "${NOGUI}" == "false" && -x "${ROOT_DIR}/scripts/pack_installer.sh" ]]; then
    "${ROOT_DIR}/scripts/pack_installer.sh" linux "${ROOT_DIR}/voq_linux_${NATIVE_ARCH}${SUFFIX}" "${ROOT_DIR}/voq-installer-linux-${NATIVE_ARCH}.sh"
fi

echo "Done! Linux artifacts (${CHANNEL}) built:"
ls -lh "${ROOT_DIR}"/voq_linux* "${ROOT_DIR}"/voq-installer-linux* 2>/dev/null || true
