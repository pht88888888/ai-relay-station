#!/usr/bin/env bash
# 发布：构建 → 复制进 incoming → 蓝绿切换 → 验收
# 用法：bash ops/release.sh [--no-build]
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
BIN="$ROOT/build/relay"
DEPLOY=/mnt/data/relay/incoming
TS=$(date +%Y%m%d-%H%M%S)
DST="$DEPLOY/relay-$TS"

[ "${1:-}" = "--no-build" ] || bash "$ROOT/ops/build.sh"
[ -f "$BIN" ] || { echo "没有 $BIN，先构建" >&2; exit 1; }

# 保证线上发布脚本与仓库同源
install -m 755 "$ROOT/ops/blue-green.sh" /mnt/data/relay/scripts/blue-green.sh

mkdir -p "$DEPLOY"
cp "$BIN" "$DST"
chmod +x "$DST"
echo "== 发布包：$DST"

bash /mnt/data/relay/scripts/blue-green.sh "$DST"

echo
echo "== 验收"
bash "$ROOT/ops/health.sh"
