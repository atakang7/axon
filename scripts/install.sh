#!/bin/sh
# Installs Axon on Linux and macOS, and gets it ready:
#   curl -fsSL https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.sh | sh
set -eu

from="${AXON_DOWNLOAD:-https://github.com/atakang7/axon/releases/latest/download}"
dir="${AXON_INSTALL_DIR:-$HOME/.local/bin}"

stop() { echo "axon: $*" >&2; exit 1; }

case $(uname -s) in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) stop "on Windows, run this in PowerShell: irm https://raw.githubusercontent.com/atakang7/axon/main/scripts/install.ps1 | iex" ;;
esac
case $(uname -m) in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) stop "there is no Axon for this processor ($(uname -m))" ;;
esac
name="axon_${os}_${arch}" # as scripts/ship.sh names it

mkdir -p "$dir"
tmp=$(mktemp -d "$dir/.axon.XXXXXX") # next to its place, so that moving it is one step
trap 'rm -rf "$tmp"' EXIT HUP INT TERM

echo "Getting Axon..."
curl -fsSL --retry 3 --retry-delay 1 "$from/$name" -o "$tmp/axon" || stop "could not download $from/$name"
curl -fsSL --retry 3 --retry-delay 1 "$from/checksums.txt" -o "$tmp/sums" || stop "could not download the checksums"
want=$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1 }' "$tmp/sums")
if command -v sha256sum >/dev/null; then got=$(sha256sum < "$tmp/axon"); else got=$(shasum -a 256 < "$tmp/axon"); fi
[ -n "$want" ] && [ "${got%% *}" = "$want" ] || stop "the download is damaged; nothing was installed. Try again"

chmod 755 "$tmp/axon"
mv -f "$tmp/axon" "$dir/axon"
echo "Installed $("$dir/axon" --version) in $dir"

# Typing "axon" should work from now on, without the user editing anything.
case ":$PATH:" in
  *":$dir:"*) ;;
  *)
    line="export PATH=\"$dir:\$PATH\""
    case "${SHELL##*/}-$os" in
      zsh-*) rc="${ZDOTDIR:-$HOME}/.zshrc" ;;
      bash-darwin) rc="$HOME/.bash_profile" ;;
      bash-*) rc="$HOME/.bashrc" ;;
      *) rc="" ;;
    esac
    if [ -z "$rc" ]; then
      echo "Add $dir to your PATH to start it by typing axon."
    elif grep -qsF "$line" "$rc" || printf '\n# Axon\n%s\n' "$line" >> "$rc"; then
      echo "In a new terminal, axon starts it."
    fi
    ;;
esac

# A person is watching: finish the job. Piped into sh, this script is the
# input, so the terminal has to be named.
if [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
  "$dir/axon" setup </dev/tty || echo "Axon is installed. To finish: $dir/axon setup"
else
  echo "To finish: $dir/axon setup"
fi
