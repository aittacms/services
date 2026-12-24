#!/usr/bin/env bash
set -euo pipefail

version="0.0.1"
repo="https://github.com/pantheon-lab/goctl-openapi/releases/download/v${version}"
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
project_dir="$(cd "${script_dir}/.." && pwd)"

case "$(uname -s)/$(uname -m)" in
  Darwin/x86_64)
    platform="darwin_amd64"
    checksum="914be479a89900c00705dc85955a8f6357068563531cf51ee4cf18c93106b27b"
    ;;
  Darwin/arm64)
    platform="darwin_arm64"
    checksum="d0c58db61aed5e0cd0f3d7890edf02c2b3e26531b5725d66eccc3a5153fdc962"
    ;;
  Linux/x86_64)
    platform="linux_amd64"
    checksum="308850ba42020525f75363bdd24e36c776ce42792d6773e271d3683863664712"
    ;;
  Linux/aarch64|Linux/arm64)
    platform="linux_arm64"
    checksum="7290928753981b71f886f694adf40c49965bdcd2f8724496c3a2e972d0def224"
    ;;
  *)
    echo "unsupported goctl-openapi platform: $(uname -s)/$(uname -m)" >&2
    exit 1
    ;;
esac

tool_dir="${project_dir}/.tools/goctl-openapi/v${version}/${platform}"
binary="${tool_dir}/goctl-openapi"
archive="${tool_dir}/goctl-openapi_${version}_${platform}.tar.gz"

if [[ ! -f "${archive}" ]]; then
  mkdir -p "${tool_dir}"
  curl --fail --location --silent --show-error \
    "${repo}/goctl-openapi_${version}_${platform}.tar.gz" \
    --output "${archive}"
fi

actual="$(shasum -a 256 "${archive}" | awk '{print $1}')"
if [[ "${actual}" != "${checksum}" ]]; then
  echo "goctl-openapi checksum mismatch: expected ${checksum}, got ${actual}" >&2
  exit 1
fi
# Always restore the executable from the verified release archive before use,
# so a modified cache binary cannot bypass the archive checksum gate.
tar -xzf "${archive}" -C "${tool_dir}" goctl-openapi
chmod +x "${binary}"

actual_version="$(${binary} -version)"
if [[ "${actual_version}" != "goctl-openapi version ${version} "* ]]; then
  echo "unexpected goctl-openapi version: ${actual_version}" >&2
  exit 1
fi

exec "${binary}" "$@"
