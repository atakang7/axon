#!/bin/sh
set -eu

repo="atakang7/axon"
install_dir="${AXON_INSTALL_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  *)
    echo "axon: unsupported OS '$os'. On Windows, download axon_windows_amd64.exe from https://github.com/${repo}/releases/latest." >&2
    exit 1
    ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *)
    echo "axon: unsupported architecture '$arch' (supported: amd64, arm64)." >&2
    exit 1
    ;;
esac

asset="axon_${os}_${arch}"
url="https://github.com/${repo}/releases/latest/download"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

echo "axon: downloading latest ${os}/${arch} release..."
curl -fL --retry 3 --retry-delay 1 "$url/$asset" -o "$tmp/$asset"
curl -fsSL --retry 3 --retry-delay 1 "$url/checksums.txt" -o "$tmp/checksums.txt"

want=$(awk -v name="$asset" '{ sub(/^\*/, "", $2) } $2 == name { print $1 }' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$tmp/$asset" | cut -d' ' -f1)
else
  got=$(shasum -a 256 "$tmp/$asset" | cut -d' ' -f1)
fi
if [ -z "$want" ] || [ "$want" != "$got" ]; then
  echo "axon: checksum mismatch for $asset; nothing was installed." >&2
  exit 1
fi

mkdir -p "$install_dir"
install -m 0755 "$tmp/$asset" "$install_dir/axon"

echo "axon: installed to $install_dir/axon"

case ":${PATH}:" in
  *":${install_dir}:"*) ;;
  *)
    echo "axon: add $install_dir to PATH, for example:" >&2
    echo "  export PATH=\"$install_dir:\$PATH\"" >&2
    ;;
esac

"$install_dir/axon" --version
