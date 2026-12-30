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
DIST="standard"
DEBUG_MODE=0
UNSIGNED_MODE=0
ALL_FLAVORS=0

usage() {
    cat <<USAGE
Usage: ./scripts/build_mobile.sh [options]
Options:
  --standard       Build standard flavor with PQC OTA -> voq.apk (default)
  --fdroid         Build F-Droid compliant flavor (no self-updater) -> voq-fdroid.apk
  --all-flavors    Build both standard (voq.apk) and fdroid (voq-fdroid.apk)
  --unsigned       Build unsigned release APK (-PUNSIGNED_RELEASE=true, no ExpectedAPKSigSHA256)
  --test           Build devtest Debug APK (io.github.v33r1e.voq.test) -> voq_test.apk
  --debug          Build prod Debug APK -> voq_debug.apk (or voq-fdroid_debug.apk)
  -h, --help       Show this help message
USAGE
}

for arg in "$@"; do
    case "$arg" in
        --test)
            CHANNEL="test"
            ;;
        --debug)
            DEBUG_MODE=1
            ;;
        --fdroid)
            DIST="fdroid"
            ;;
        --standard)
            DIST="standard"
            ;;
        --all-flavors)
            ALL_FLAVORS=1
            ;;
        --unsigned)
            UNSIGNED_MODE=1
            ;;
        -h|--help)
            usage
            exit 0
            ;;
        *)
            echo "Unknown option: $arg" >&2
            usage
            exit 1
            ;;
    esac
done

mkdir -p "${LIBS_DIR}" "${RAW_RES_DIR}"

MUSIC_FILE=""
if [[ -f "${ROOT_DIR}/music/ringtone.mp3" ]]; then
    MUSIC_FILE="${ROOT_DIR}/music/ringtone.mp3"
else
    MUSIC_FILE=$(find "${ROOT_DIR}/music" "${ROOT_DIR}/sounds" -type f -name "*.mp3" 2>/dev/null | head -n 1 || true)
fi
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

GRADLE_BIN=""
if [[ -x "${ANDROID_DIR}/gradlew" ]]; then
    GRADLE_BIN="./gradlew"
elif command -v gradle >/dev/null 2>&1; then
    GRADLE_BIN="gradle"
else
    echo "Error: Gradle wrapper not found at ${ANDROID_DIR}/gradlew." >&2
    exit 1
fi

build_one_flavor() {
    local dist="$1"
    local self_updater="true"
    local dist_cap="Standard"
    if [[ "${dist}" == "fdroid" ]]; then
        self_updater="false"
        dist_cap="Fdroid"
    fi

    echo "=== VOQ Android Builder [channel=${CHANNEL}, distribution=${dist}, self_updater=${self_updater}, unsigned=${UNSIGNED_MODE}] ==="
    echo "Building Go Mobile AAR (API 26+, ARMv7 + ARM64, stripped, trimpath)..."
    (
        cd "${GO_DIR}"
        export CGO_CFLAGS="${CGO_CFLAGS:-} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~"
        export CGO_CXXFLAGS="${CGO_CXXFLAGS:-} -ffile-prefix-map=${ROOT_DIR}=. -ffile-prefix-map=${HOME}=~"
        export GOFLAGS="${GOFLAGS:-} -buildvcs=false"

        local expected_sig="${EXPECTED_APK_SIG_SHA256:-}"
        local ks_file="${ANDROID_KEYSTORE_FILE:-${KEYSTORE_FILE:-}}"
        if [[ "${UNSIGNED_MODE}" -eq 1 ]]; then
            expected_sig=""
        elif [[ "${CHANNEL}" == "prod" && "${DEBUG_MODE}" -eq 0 && -z "${expected_sig}" && -n "${ks_file}" && -f "${ks_file}" ]] && command -v keytool >/dev/null 2>&1; then
            local ks_pass="${ANDROID_KEYSTORE_PASSWORD:-${KEYSTORE_PASSWORD:-}}"
            local ks_alias="${ANDROID_KEY_ALIAS:-${KEY_ALIAS:-}}"
            local alias_arg=()
            [[ -n "${ks_alias}" ]] && alias_arg=(-alias "${ks_alias}")
            expected_sig=$(keytool -list -v -keystore "${ks_file}" -storepass "${ks_pass}" "${alias_arg[@]}" 2>/dev/null | awk -F'SHA256: ' '/SHA256:/{gsub(/:/,"",$2); print tolower($2); exit}')
        fi

        local mobile_ldflags="-s -w -X nostr_bbs/pkg/models.BuildChannel=${CHANNEL} -X nostr_bbs/pkg/models.SelfUpdaterEnabled=${self_updater}"
        if [[ -n "${expected_sig}" ]]; then
            mobile_ldflags="${mobile_ldflags} -X nostr_bbs/pkg/security.ExpectedAPKSigSHA256=${expected_sig}"
        fi

        rm -f "${LIBS_DIR}/mobile.aar"
        "${GOMOBILE_CMD}" bind -trimpath -target=android/arm,android/arm64 -androidapi 26 -ldflags="${mobile_ldflags}" -o "${LIBS_DIR}/mobile.aar" ./pkg/mobile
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

    local build_task=""
    local output_apk=""
    local unsigned_apk=""
    local target_root_apk=""
    local gradle_args=()

    if [[ "${CHANNEL}" == "test" ]]; then
        build_task="assembleDevtest${dist_cap}Debug"
        output_apk="${ANDROID_DIR}/app/build/outputs/apk/devtest${dist_cap}/debug/app-devtest-${dist}-debug.apk"
        target_root_apk="${ROOT_DIR}/voq_test.apk"
    elif [[ "${DEBUG_MODE}" -eq 1 ]]; then
        build_task="assembleProd${dist_cap}Debug"
        output_apk="${ANDROID_DIR}/app/build/outputs/apk/prod${dist_cap}/debug/app-prod-${dist}-debug.apk"
        if [[ "${dist}" == "fdroid" ]]; then
            target_root_apk="${ROOT_DIR}/voq-fdroid_debug.apk"
        else
            target_root_apk="${ROOT_DIR}/voq_debug.apk"
        fi
    else
        build_task="assembleProd${dist_cap}Release"
        output_apk="${ANDROID_DIR}/app/build/outputs/apk/prod${dist_cap}/release/app-prod-${dist}-release.apk"
        unsigned_apk="${ANDROID_DIR}/app/build/outputs/apk/prod${dist_cap}/release/app-prod-${dist}-release-unsigned.apk"
        if [[ "${dist}" == "fdroid" ]]; then
            target_root_apk="${ROOT_DIR}/voq-fdroid.apk"
        else
            target_root_apk="${ROOT_DIR}/voq.apk"
        fi
        if [[ "${UNSIGNED_MODE}" -eq 1 ]]; then
            gradle_args+=(-PUNSIGNED_RELEASE=true)
            output_apk="${unsigned_apk}"
        fi
    fi

    echo "Building Android APK with Gradle (${build_task}, unsigned=${UNSIGNED_MODE})..."
    (
        cd "${ANDROID_DIR}"
        if [[ "${UNSIGNED_MODE}" -eq 1 ]]; then
            env -u ANDROID_KEYSTORE_FILE -u ANDROID_KEYSTORE_PASSWORD -u ANDROID_KEY_ALIAS -u ANDROID_KEY_PASSWORD \
                "${GRADLE_BIN}" "${build_task}" "${gradle_args[@]}" --rerun-tasks
        else
            "${GRADLE_BIN}" "${build_task}" "${gradle_args[@]}" --rerun-tasks
        fi
    )

    if [[ ! -f "${output_apk}" && -n "${unsigned_apk}" && -f "${unsigned_apk}" ]]; then
        output_apk="${unsigned_apk}"
    fi

    if [[ -f "${output_apk}" ]]; then
        cp -f "${output_apk}" "${target_root_apk}"
        echo "Done! APK ready:"
        ls -lh "${target_root_apk}"
    else
        echo "Error: expected APK not found at ${output_apk}" >&2
        exit 1
    fi
}

if [[ "${ALL_FLAVORS}" -eq 1 ]]; then
    build_one_flavor "standard"
    build_one_flavor "fdroid"
else
    build_one_flavor "${DIST}"
fi
