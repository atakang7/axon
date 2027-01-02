#!/bin/sh
# Installs Axon, or updates it. With the word "desktop" it adds Axon Desktop:
#   curl -fsSL https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.sh | sh -s desktop
set -eu

repo="atakang7/axon"
install_dir="${AXON_INSTALL_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  *)
    echo "axon: unsupported OS '$os'. On Windows, run in PowerShell: irm https://raw.githubusercontent.com/${repo}/main/scripts/install.ps1 | iex" >&2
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

url="https://github.com/${repo}/releases/latest/download"
desktop=""
if [ "${1:-}" = desktop ]; then
  desktop="axon-desktop_${os}_${arch}"
  case "$desktop" in
    *_darwin_arm64|*_linux_amd64) ;;
    *) echo "axon: Axon Desktop is not built for ${os}/${arch} yet; installing Axon without it." >&2; desktop="" ;;
  esac
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

# fetch <asset> <file with its checksum> <name to install it as>
fetch() {
  echo "axon: downloading $1..."
  curl -fL --retry 3 --retry-delay 1 "$url/$1" -o "$tmp/$1"
  curl -fsSL --retry 3 --retry-delay 1 "$url/$2" -o "$tmp/$2"
  want=$(awk -v name="$1" '{ sub(/^\*/, "", $2) } $2 == name { print $1 }' "$tmp/$2")
  if command -v sha256sum >/dev/null 2>&1; then
    got=$(sha256sum "$tmp/$1" | cut -d' ' -f1)
  else
    got=$(shasum -a 256 "$tmp/$1" | cut -d' ' -f1)
  fi
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    echo "axon: checksum mismatch for $1; it was not installed." >&2
    exit 1
  fi
  mkdir -p "$install_dir"
  install -m 0755 "$tmp/$1" "$install_dir/$3"
  echo "axon: installed to $install_dir/$3"
}

fetch "axon_${os}_${arch}" checksums.txt axon
[ -z "$desktop" ] || fetch "$desktop" "$desktop.sha256" axon-desktop

case ":${PATH}:" in
  *":${install_dir}:"*) ;;
  *)
    echo "axon: add $install_dir to PATH, for example:" >&2
    echo "  export PATH=\"$install_dir:\$PATH\"" >&2
    ;;
esac

"$install_dir/axon" get terminal coder daemon || echo "axon: the rest comes on first use." >&2
"$install_dir/axon" --version
