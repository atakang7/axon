#!/bin/sh
set -eu

repo="atakang7/axon"
install_dir="${AXON_INSTALL_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux|darwin) ;;
  *)
    echo "axon: unsupported OS '$os'. On Windows, run this installer inside WSL2." >&2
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

asset="axon-${os}-${arch}.tar.gz"
url="https://github.com/${repo}/releases/latest/download/${asset}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

mkdir -p "$install_dir"
echo "axon: downloading latest ${os}/${arch} release..."
curl -fL --retry 3 --retry-delay 1 "$url" -o "$tmp/axon.tar.gz"
tar -xzf "$tmp/axon.tar.gz" -C "$tmp" axon
install -m 0755 "$tmp/axon" "$install_dir/axon"

echo "axon: installed to $install_dir/axon"

case ":${PATH}:" in
  *":${install_dir}:"*) ;;
  *)
    echo "axon: add $install_dir to PATH, for example:" >&2
    echo "  export PATH=\"$install_dir:\$PATH\"" >&2
    ;;
esac

"$install_dir/axon" --version

# A person is watching: finish the job. Piped into sh, this script is the
# input, so the terminal has to be named.
if [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
  "$install_dir/axon" setup </dev/tty || echo "axon is installed. To finish: axon setup"
else
  echo "axon: next, run: axon setup"
fi
