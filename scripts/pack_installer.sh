#!/usr/bin/env bash
# ==============================================================================
# Pack a compiled VOQ binary into a single-file self-extracting shell installer
# Usage: ./scripts/pack_installer.sh <linux|macos> <binary_path> <output_path>
# ==============================================================================
set -euo pipefail

if [[ $# -lt 3 ]]; then
    echo "Usage: $0 <linux|macos> <binary_path> <output_path>" >&2
    exit 1
fi

TARGET_OS="$1"
BINARY_PATH="$2"
OUTPUT_PATH="$3"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
case "${TARGET_OS}" in
    linux)
        TMPL="${SCRIPT_DIR}/installers/linux_installer.sh.tmpl"
        ;;
    macos|darwin)
        TMPL="${SCRIPT_DIR}/installers/macos_installer.sh.tmpl"
        ;;
    *)
        echo "❌ Unsupported target OS: ${TARGET_OS} (expected linux or macos)" >&2
        exit 1
        ;;
esac

if [[ ! -f "${TMPL}" ]]; then
    echo "❌ Installer template not found: ${TMPL}" >&2
    exit 1
fi
if [[ ! -f "${BINARY_PATH}" ]]; then
    echo "❌ Binary not found: ${BINARY_PATH}" >&2
    exit 1
fi

calc_sha256() {
    local f="$1"
    if command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$f" | awk '{print $1}'
    elif command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$f" | awk '{print $1}'
    elif command -v openssl >/dev/null 2>&1; then
        openssl dgst -sha256 "$f" | awk '{print $NF}'
    else
        echo "❌ No SHA-256 tool found (shasum/sha256sum/openssl)" >&2
        exit 1
    fi
}

BIN_SHA256="$(calc_sha256 "${BINARY_PATH}")"
BIN_NAME="$(basename "${BINARY_PATH}")"
ICON_ICNS="${SCRIPT_DIR}/../assets/icons/voq.icns"
ICON_PNG="${SCRIPT_DIR}/../assets/icons/voq.png"
TMP_OUT="${OUTPUT_PATH}.tmp.$$"
trap 'rm -f "${TMP_OUT}"' EXIT

mkdir -p "$(dirname "${OUTPUT_PATH}")"

# Render template placeholders (use python3 when embedding large base64 icon to avoid BSD sed line-length limits)
if [[ "${TARGET_OS}" == "macos" || "${TARGET_OS}" == "darwin" ]] && [[ -f "${ICON_ICNS}" ]] && command -v python3 >/dev/null 2>&1; then
    python3 - "${TMPL}" "${TMP_OUT}" "${BIN_SHA256}" "${BIN_NAME}" "${ICON_ICNS}" <<'PY'
import base64, sys
tmpl_path, out_path, sha, name, icon_path = sys.argv[1:6]
with open(tmpl_path, "r", encoding="utf-8") as f:
    text = f.read()
with open(icon_path, "rb") as f:
    icon_b64 = base64.b64encode(f.read()).decode("ascii")
text = (
    text.replace("__VOQ_EXPECTED_SHA256__", sha)
        .replace("__VOQ_PAYLOAD_NAME__", name)
        .replace("__VOQ_ICON_ICNS_B64__", icon_b64)
)
with open(out_path, "w", encoding="utf-8") as f:
    f.write(text)
PY
elif [[ "${TARGET_OS}" == "linux" ]] && [[ -f "${ICON_PNG}" ]] && command -v python3 >/dev/null 2>&1; then
    python3 - "${TMPL}" "${TMP_OUT}" "${BIN_SHA256}" "${BIN_NAME}" "${ICON_PNG}" <<'PY'
import base64, sys
tmpl_path, out_path, sha, name, icon_path = sys.argv[1:6]
with open(tmpl_path, "r", encoding="utf-8") as f:
    text = f.read()
with open(icon_path, "rb") as f:
    icon_b64 = base64.b64encode(f.read()).decode("ascii")
text = (
    text.replace("__VOQ_EXPECTED_SHA256__", sha)
        .replace("__VOQ_PAYLOAD_NAME__", name)
        .replace("__VOQ_ICON_PNG_B64__", icon_b64)
)
with open(out_path, "w", encoding="utf-8") as f:
    f.write(text)
PY
else
    sed -e "s|__VOQ_EXPECTED_SHA256__|${BIN_SHA256}|g" \
        -e "s|__VOQ_PAYLOAD_NAME__|${BIN_NAME}|g" \
        -e "s|__VOQ_ICON_ICNS_B64__||g" \
        -e "s|__VOQ_ICON_PNG_B64__||g" \
        "${TMPL}" > "${TMP_OUT}"
fi

printf '\n__VOQ_PAYLOAD_BELOW__\n' >> "${TMP_OUT}"
gzip -9 -c "${BINARY_PATH}" | base64 >> "${TMP_OUT}"

chmod 0755 "${TMP_OUT}"
mv -f "${TMP_OUT}" "${OUTPUT_PATH}"

echo "✅ Packed self-extracting installer: ${OUTPUT_PATH} (sha256=${BIN_SHA256:0:16}...)"
