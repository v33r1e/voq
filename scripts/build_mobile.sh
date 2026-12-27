#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
GO_DIR="${ROOT_DIR}/go"
ANDROID_DIR="${ROOT_DIR}/android"
LIBS_DIR="${ANDROID_DIR}/app/libs"
RAW_RES_DIR="${ANDROID_DIR}/app/src/main/res/raw"

export PATH="${PATH}:${HOME}/go/bin"

# Auto-detect JAVA_HOME (JDK 17) if unset
if [[ -z "${JAVA_HOME:-}" ]]; then
    if [[ -d "/Library/Java/JavaVirtualMachines/jdk-17.jdk/Contents/Home" ]]; then
        export JAVA_HOME="/Library/Java/JavaVirtualMachines/jdk-17.jdk/Contents/Home"
    elif [[ -d "/usr/lib/jvm/java-17-openjdk-amd64" ]]; then
        export JAVA_HOME="/usr/lib/jvm/java-17-openjdk-amd64"
    elif [[ -d "/usr/lib/jvm/java-17-openjdk-arm64" ]]; then
        export JAVA_HOME="/usr/lib/jvm/java-17-openjdk-arm64"
    fi
fi
if [[ -n "${JAVA_HOME:-}" ]]; then
    export PATH="${JAVA_HOME}/bin:${PATH}"
fi

# Auto-detect ANDROID_HOME if unset
if [[ -z "${ANDROID_HOME:-}" ]]; then
    for cand in \
        "${ANDROID_SDK_ROOT:-}" \
        "${HOME}/Library/Android/sdk" \
        "${HOME}/Android/Sdk"; do
        if [[ -n "${cand}" && -d "${cand}" ]]; then
            export ANDROID_HOME="${cand}"
            break
        fi
    done
fi

# Auto-detect ANDROID_NDK_HOME if unset
if [[ -z "${ANDROID_NDK_HOME:-}" && -n "${ANDROID_HOME:-}" ]]; then
    if [[ -d "${ANDROID_HOME}/ndk" ]]; then
        LATEST_NDK="$(ls -1 "${ANDROID_HOME}/ndk" 2>/dev/null | sort -V | tail -n 1 || true)"
        if [[ -n "${LATEST_NDK}" && -d "${ANDROID_HOME}/ndk/${LATEST_NDK}" ]]; then
            export ANDROID_NDK_HOME="${ANDROID_HOME}/ndk/${LATEST_NDK}"
        fi
    elif [[ -d "${ANDROID_HOME}/ndk-bundle" ]]; then
        export ANDROID_NDK_HOME="${ANDROID_HOME}/ndk-bundle"
    fi
fi

if [[ -z "${ANDROID_HOME:-}" || ! -d "${ANDROID_HOME}" ]]; then
    echo "Error: ANDROID_HOME is not set or directory does not exist." >&2
    echo "Set ANDROID_HOME and ANDROID_NDK_HOME before running this script (see INSTALL.md)." >&2
    exit 1
fi
if [[ -z "${ANDROID_NDK_HOME:-}" || ! -d "${ANDROID_NDK_HOME}" ]]; then
    echo "Error: ANDROID_NDK_HOME is not set or directory does not exist." >&2
    exit 1
fi

CHANNEL="prod"
DEBUG_MODE=0
for arg in "$@"; do
    case "$arg" in
        --test)
            CHANNEL="test"
            ;;
        --debug)
            DEBUG_MODE=1
            ;;
        -h|--help)
            cat <<USAGE
Usage: ./scripts/build_mobile.sh [options]
Options:
  --test    Build devtest Debug APK (voq_test.apk)
  --debug   Build prod Debug APK (voq_debug.apk)
USAGE
            exit 0
            ;;
        *)
            echo "Unknown option: $arg" >&2
            exit 1
            ;;
    esac
done

echo "=== VOQ Android Builder [channel=${CHANNEL}] ==="
mkdir -p "${LIBS_DIR}" "${RAW_RES_DIR}"

MUSIC_FILE=$(find "${ROOT_DIR}/music" "${ROOT_DIR}/sounds" -type f -name "*.mp3" 2>/dev/null | head -n 1 || true)
if [[ -n "${MUSIC_FILE}" && -f "${MUSIC_FILE}" ]]; then
    echo "Embedding MP3 ringtone into APK: ${MUSIC_FILE}"
    cp -f "${MUSIC_FILE}" "${RAW_RES_DIR}/ringtone.mp3"
fi

GOMOBILE_CMD="$(command -v gomobile || true)"
if [[ -z "${GOMOBILE_CMD}" && -x "${HOME}/go/bin/gomobile" ]]; then
    GOMOBILE_CMD="${HOME}/go/bin/gomobile"
fi
if [[ -z "${GOMOBILE_CMD}" ]]; then
    echo "Error: gomobile not found. Install it with:" >&2
    echo "  go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init" >&2
    exit 1
fi

echo "Building Go Mobile AAR (API 26+, ARMv7 + ARM64, stripped, trimpath)..."
(
    cd "${GO_DIR}"
    export CGO_CFLAGS="${CGO_CFLAGS:-} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~"
    export CGO_CXXFLAGS="${CGO_CXXFLAGS:-} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~"
    export GOFLAGS="${GOFLAGS:-} -buildvcs=false"

    EXPECTED_APK_SIG_SHA256="${EXPECTED_APK_SIG_SHA256:-}"
    KS_FILE="${ANDROID_KEYSTORE_FILE:-${KEYSTORE_FILE:-}}"
    if [[ "${CHANNEL}" == "prod" && -z "${EXPECTED_APK_SIG_SHA256}" && -n "${KS_FILE}" && -f "${KS_FILE}" ]] && command -v keytool >/dev/null 2>&1; then
        KS_PASS="${ANDROID_KEYSTORE_PASSWORD:-${KEYSTORE_PASSWORD:-}}"
        KS_ALIAS="${ANDROID_KEY_ALIAS:-${KEY_ALIAS:-}}"
        ALIAS_ARG=()
        [[ -n "${KS_ALIAS}" ]] && ALIAS_ARG=(-alias "${KS_ALIAS}")
        EXPECTED_APK_SIG_SHA256=$(keytool -list -v -keystore "${KS_FILE}" -storepass "${KS_PASS}" "${ALIAS_ARG[@]}" 2>/dev/null | awk -F'SHA256: ' '/SHA256:/{gsub(/:/,"",$2); print tolower($2); exit}')
    fi

    MOBILE_LDFLAGS="-s -w -X nostr_bbs/pkg/models.BuildChannel=${CHANNEL}"
    if [[ -n "${EXPECTED_APK_SIG_SHA256}" ]]; then
        MOBILE_LDFLAGS="${MOBILE_LDFLAGS} -X nostr_bbs/pkg/security.ExpectedAPKSigSHA256=${EXPECTED_APK_SIG_SHA256}"
    fi

    "${GOMOBILE_CMD}" bind -trimpath -target=android/arm,android/arm64 -androidapi 26 -ldflags="${MOBILE_LDFLAGS}" -o "${LIBS_DIR}/mobile.aar" ./pkg/mobile
)

if command -v python3 >/dev/null 2>&1; then
    python3 - "${LIBS_DIR}/mobile.aar" "${GO_DIR}" "${HOME}" <<'PY'
import zipfile, os, shutil, sys
aar_path = os.path.abspath(sys.argv[1])
go_dir_bytes = os.path.abspath(sys.argv[2]).encode("utf-8")
home_bytes = os.path.abspath(sys.argv[3]).encode("utf-8")
tmp_path = aar_path + ".tmp"
with zipfile.ZipFile(aar_path, "r") as zin, zipfile.ZipFile(tmp_path, "w", compression=zipfile.ZIP_DEFLATED) as zout:
    for item in zin.infolist():
        data = zin.read(item.filename)
        if item.filename.endswith(".so"):
            if go_dir_bytes in data:
                data = data.replace(go_dir_bytes, b"." + b" " * (len(go_dir_bytes) - 1))
            if home_bytes in data:
                data = data.replace(home_bytes, b"~" + b" " * (len(home_bytes) - 1))
        zout.writestr(item, data)
shutil.move(tmp_path, aar_path)
PY
fi

GRADLE_BIN=""
if [[ -x "${ANDROID_DIR}/gradlew" ]]; then
    GRADLE_BIN="./gradlew"
elif command -v gradle >/dev/null 2>&1; then
    GRADLE_BIN="gradle"
else
    echo "Error: Gradle wrapper not found at ${ANDROID_DIR}/gradlew." >&2
    exit 1
fi

if [[ "${CHANNEL}" == "test" ]]; then
    BUILD_TASK="assembleDevtestDebug"
    OUTPUT_APK="${ANDROID_DIR}/app/build/outputs/apk/devtest/debug/app-devtest-debug.apk"
    TARGET_ROOT_APK="${ROOT_DIR}/voq_test.apk"
elif [[ "${DEBUG_MODE}" -eq 1 ]]; then
    BUILD_TASK="assembleProdDebug"
    OUTPUT_APK="${ANDROID_DIR}/app/build/outputs/apk/prod/debug/app-prod-debug.apk"
    TARGET_ROOT_APK="${ROOT_DIR}/voq_debug.apk"
else
    BUILD_TASK="assembleProdRelease"
    OUTPUT_APK="${ANDROID_DIR}/app/build/outputs/apk/prod/release/app-prod-release.apk"
    TARGET_ROOT_APK="${ROOT_DIR}/voq.apk"
fi

echo "Building Android APK with Gradle (${BUILD_TASK})..."
(
    cd "${ANDROID_DIR}"
    "${GRADLE_BIN}" "${BUILD_TASK}" --rerun-tasks
)

if [[ ! -f "${OUTPUT_APK}" && "${CHANNEL}" == "prod" && "${DEBUG_MODE}" -eq 0 ]]; then
    UNSIGNED_APK="${ANDROID_DIR}/app/build/outputs/apk/prod/release/app-prod-release-unsigned.apk"
    [[ -f "${UNSIGNED_APK}" ]] && OUTPUT_APK="${UNSIGNED_APK}"
fi

if [[ -f "${OUTPUT_APK}" ]]; then
    cp -f "${OUTPUT_APK}" "${TARGET_ROOT_APK}"
    echo "Done! APK ready:"
    ls -lh "${TARGET_ROOT_APK}"
else
    echo "Error: expected APK not found at ${OUTPUT_APK}" >&2
    exit 1
fi
