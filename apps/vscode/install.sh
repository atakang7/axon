#!/usr/bin/env sh
set -eu
cd "$(dirname "$0")"
if command -v pnpm >/dev/null 2>&1; then
  pnpm install --frozen-lockfile
elif command -v npx >/dev/null 2>&1; then
  npx --yes pnpm@11.25.0 install --frozen-lockfile
else
  COREPACK_ENABLE_DOWNLOAD_PROMPT=0 corepack pnpm@11.25.0 install --frozen-lockfile
fi
node scripts/install.cjs "$@"
