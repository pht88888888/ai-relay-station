#!/usr/bin/env bash
# 把 relay 部署到香港服务器（蓝绿、零停机）。
#
# 用法：
#   bash scripts/deploy-hk.sh                 # 部署二进制 + 前端 + systemd 单元（蓝绿切换）
#   bash scripts/deploy-hk.sh --with-db       # 连数据库一起推送（仅首次 / 割接时用）
#   bash scripts/deploy-hk.sh --rollback      # 切回上一个槽位（用服务器上已有的旧二进制）
#
# 前置：已 `cd web && bun run build`，且产物在 dist/relay
set -euo pipefail

HOST="${RELAY_HK_HOST:-<BUILD_IP>}"
PORT="${RELAY_HK_PORT:-38716}"
USER_="${RELAY_HK_USER:-root}"
PASSFILE="${RELAY_HK_PASSFILE:-/root/.relay-hk-pass}"
SSH="sshpass -f $PASSFILE ssh -o StrictHostKeyChecking=no -p $PORT $USER_@$HOST"
SCP="sshpass -f $PASSFILE scp -o StrictHostKeyChecking=no -P $PORT"

WITH_DB=0
ROLLBACK=0
for a in "$@"; do
  [ "$a" = "--with-db" ] && WITH_DB=1
  [ "$a" = "--rollback" ] && ROLLBACK=1
done

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TS=$(date +%Y%m%d-%H%M%S)

if [ "$ROLLBACK" = "1" ]; then
  echo "==> 回滚到上一个槽位"
  $SSH "bash /opt/relay/scripts/blue-green.sh --rollback"
  exit $?
fi

echo "==> 校验产物"
[ -x "$ROOT/dist/relay" ] || { echo "缺少 dist/relay，先跑 go build"; exit 1; }
[ -f "$ROOT/internal/webui/dist/index.html" ] || { echo "缺少前端产物"; exit 1; }
ls -lh "$ROOT/dist/relay" | awk '{print "    relay: "$5}'

echo "==> 上传"
$SSH "mkdir -p /opt/relay/{bin,data,deploy,scripts,incoming,state}"
$SCP "$ROOT/dist/relay" "$USER_@$HOST:/opt/relay/incoming/relay-$TS"
$SCP "$ROOT/deploy/relay-blue.service" "$ROOT/deploy/relay-green.service" "$USER_@$HOST:/opt/relay/deploy/"
$SCP "$ROOT/deploy/nginx-relay.conf" "$USER_@$HOST:/opt/relay/deploy/nginx-relay.conf"
$SCP "$ROOT/scripts/blue-green.sh" "$USER_@$HOST:/opt/relay/scripts/blue-green.sh"
if [ "$WITH_DB" = "1" ]; then
  [ -f "$ROOT/data/relay.db" ] || { echo "缺少 data/relay.db"; exit 1; }
  echo "    （请确认 data/relay.db 已 checkpoint）"
  $SCP "$ROOT/data/relay.db" "$USER_@$HOST:/opt/relay/data/relay.db.new"
fi

echo "==> 一次性准备（幂等）：nginx upstream 走 snippet，保留当前槽位不变"
$SSH 'set -e
if ! grep -q "relay-upstream.conf" /etc/nginx/conf.d/relay.conf 2>/dev/null; then
  # 首次迁移到蓝绿：把当前后端的端口固定为默认 snippet，再换主配置
  PORT_NOW=$(grep -oE "server 127\.0\.0\.1:[0-9]+;" /etc/nginx/conf.d/relay.conf | head -1 | grep -oE "[0-9]+;" | tr -d ";")
  [ -n "$PORT_NOW" ] || PORT_NOW=3000
  printf "    server 127.0.0.1:%s;\n" "$PORT_NOW" > /etc/nginx/snippets/relay-upstream.conf
  chmod 644 /etc/nginx/snippets/relay-upstream.conf
  cp /opt/relay/deploy/nginx-relay.conf /etc/nginx/conf.d/relay.conf
  nginx -t && nginx -s reload
  echo "    nginx 已改为 snippet 模式（当前 :$PORT_NOW）"
else
  echo "    nginx 已是 snippet 模式"
fi
'

if [ "$WITH_DB" = "1" ]; then
  echo "==> 切换数据库"
  $SSH 'set -e
  if [ -f /opt/relay/data/relay.db ]; then cp /opt/relay/data/relay.db /opt/relay/data/relay.db.bak-$(date +%m%d%H%M); fi
  rm -f /opt/relay/data/relay.db-wal /opt/relay/data/relay.db-shm
  mv /opt/relay/data/relay.db.new /opt/relay/data/relay.db'
fi

echo "==> 蓝绿切换"
$SSH "chmod +x /opt/relay/scripts/blue-green.sh && bash /opt/relay/scripts/blue-green.sh /opt/relay/incoming/relay-$TS"

echo "==> 完成后校验（公网入口 + 版本）"
$SSH 'set -e
curl -fsS --max-time 5 -H "Host: hk.jiulingssh.xyz" http://127.0.0.1/healthz; echo
echo "当前槽位：$(cat /opt/relay/state/active 2>/dev/null || echo unknown)"
systemctl is-active relay-blue relay-green 2>/dev/null | paste -sd"/" || true
curl -fsS -k --max-time 5 https://hk.jiulingssh.xyz/healthz >/dev/null && echo "https 正常"
'
echo "==> 完成"
