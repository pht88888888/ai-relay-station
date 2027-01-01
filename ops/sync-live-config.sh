#!/usr/bin/env bash
# 把线上 nginx/systemd/发布脚本抓回仓库，并显示与仓库的差异（判断线上是否被手改）
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
D="$ROOT/deploy"

cp /etc/nginx/conf.d/relay-cloud.conf              "$D/nginx/relay-cloud.conf"
cp /etc/nginx/snippets/relay-cloud-proxy.conf      "$D/nginx/relay-cloud-proxy.conf"
cp /etc/nginx/snippets/relay-cloud-upstream.conf   "$D/nginx/relay-cloud-upstream.conf"
for u in relay-cloud-blue.service relay-cloud-green.service \
         relay-cloud-backup.service relay-cloud-backup.timer \
         relay-cloud-smart-route.service relay-cloud-smart-route.timer \
         relay-cloud-backup-offsite.service relay-cloud-backup-offsite.timer; do
  cp "/etc/systemd/system/$u" "$D/systemd/$u"
done
cp /mnt/data/relay/scripts/blue-green.sh "$ROOT/ops/blue-green.sh"

echo "== 已同步线上配置到仓库，差异："
git -C "$ROOT" --no-pager diff --stat || true
echo
echo "upstream 当前指向：$(grep -oE '127\.0\.0\.1:[0-9]+' "$D/nginx/relay-cloud-upstream.conf" | head -1)"
