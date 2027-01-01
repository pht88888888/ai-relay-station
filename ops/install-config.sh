#!/usr/bin/env bash
# 把仓库里的 nginx/systemd 配置回装到系统
# 注意：relay-cloud-upstream.conf 是蓝绿切换点，绝不回装快照！
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
D="$ROOT/deploy"

install -m 600 "$D/nginx/relay-cloud.conf"        /etc/nginx/conf.d/relay-cloud.conf
install -m 644 "$D/nginx/relay-cloud-proxy.conf"  /etc/nginx/snippets/relay-cloud-proxy.conf
echo "已安装 nginx: relay-cloud.conf, relay-cloud-proxy.conf"
echo "跳过 relay-cloud-upstream.conf（当前：$(grep -oE '127\.0\.0\.1:[0-9]+' /etc/nginx/snippets/relay-cloud-upstream.conf | head -1)）"

for u in relay-cloud-blue.service relay-cloud-green.service \
         relay-cloud-backup.service relay-cloud-backup.timer \
         relay-cloud-smart-route.service relay-cloud-smart-route.timer \
         relay-cloud-backup-offsite.service relay-cloud-backup-offsite.timer; do
  [ -f "$D/systemd/$u" ] || continue
  install -m 644 "$D/systemd/$u" "/etc/systemd/system/$u"
done
systemctl daemon-reload
echo "已安装 systemd 单元并 daemon-reload"

nginx -t
nginx -s reload
echo "nginx 校验通过并已 reload"
