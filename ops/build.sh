#!/usr/bin/env bash
# 构建：前端（Bun/Vite）→ 内部 embed → Go 二进制
# 用法：bash ops/build.sh [--skip-web]
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
APP="$ROOT/app"
export PATH="/usr/local/go/bin:$HOME/.bun/bin:/usr/local/bin:$PATH"

SKIP_WEB=0
[ "${1:-}" = "--skip-web" ] && SKIP_WEB=1

command -v go >/dev/null || { echo "缺少 go，先跑 bash ops/install-toolchain.sh" >&2; exit 1; }

if [ "$SKIP_WEB" = 0 ]; then
  command -v bun >/dev/null || { echo "缺少 bun，先跑 bash ops/install-toolchain.sh" >&2; exit 1; }
  cd "$APP/web"
  [ -d node_modules ] || bun install --frozen-lockfile
  bun run build
  echo "前端构建完成：$APP/internal/webui/dist"
fi

cd "$APP"
mkdir -p "$ROOT/build"
go build -trimpath -ldflags '-s -w' -o "$ROOT/build/relay" ./cmd/relay
ls -lh "$ROOT/build/relay"
echo "构建完成：$ROOT/build/relay"
