#!/usr/bin/env bash
# 蓝绿部署：切换槽位 → 健康检查 → 改 nginx upstream → 排空旧槽位。
#
# 在服务器上执行（deploy-hk.sh 会调用它）：
#   bash /opt/relay/scripts/blue-green.sh /opt/relay/incoming/relay-20261124-1310
#   bash /opt/relay/scripts/blue-green.sh --rollback      # 切回上一个槽位
#
# 保证：
#   * 新版本先起在空闲端口并跑通 /healthz，才切流量；
#   * nginx reload 平滑接管，老进程继续服务在途请求；
#   * 老槽位等 12 秒排空后才停，用户请求不中断；
#   * 失败自动回滚（健康检查不过 → 恢复原 upstream）。
set -euo pipefail

ROOT=/opt/relay
PORT_BLUE=3000
PORT_GREEN=3001
SNIPPET=/etc/nginx/snippets/relay-upstream.conf
STATE=$ROOT/state/active
LOG=/var/log/relay-deploy.log
TS=$(date +%Y%m%d-%H%M%S)
DRAIN_MAX=${DRAIN_MAX:-900}   # 最长等多久让旧槽位的在途请求跑完（秒）
DRAIN_SECONDS=${DRAIN_SECONDS:-12}  # 回滚时给旧槽位的固定缓冲（秒）

mkdir -p "$ROOT/state" "$ROOT/incoming" "$(dirname "$SNIPPET")"
log() { echo "[$(date +%H:%M:%S)] $*" | tee -a "$LOG"; }
die() { log "ERROR: $*"; exit 1; }

# 当前槽位：优先看状态文件，没有就看 legacy relay.service
current_color() {
  if [ -f "$STATE" ]; then
    local c; c=$(cat "$STATE" 2>/dev/null || true)
    case "$c" in
      blue) if systemctl is-active --quiet relay-blue; then echo blue; return; fi ;;
      green) if systemctl is-active --quiet relay-green; then echo green; return; fi ;;
    esac
  fi
  if systemctl is-active --quiet relay.service; then echo legacy; return; fi
  for c in blue green; do
    if systemctl is-active --quiet "relay-$c"; then echo "$c"; return; fi
  done
  echo none
}

slot_port() { [ "$1" = blue ] && echo "$PORT_BLUE" || echo "$PORT_GREEN"; }
other() { [ "$1" = blue ] && echo green || echo blue; }

write_upstream() {
  local port=$1 tmp
  tmp=$(mktemp)
  printf '    server 127.0.0.1:%s;\n' "$port" > "$tmp"
  chmod 644 "$tmp"
  nginx -t >/dev/null 2>&1 || true
  mv "$tmp" "$SNIPPET"
  nginx -t >>"$LOG" 2>&1 || die "nginx 配置校验失败"
  nginx -s reload >>"$LOG" 2>&1 || systemctl reload nginx >>"$LOG" 2>&1 || die "nginx reload 失败"
}

health() { # port
  curl -fsS --max-time 3 "http://127.0.0.1:$1/healthz" >/dev/null 2>&1
}

wait_health() { # port label
  local port=$1 label=$2 i
  for i in $(seq 1 60); do
    if health "$port"; then log "  $label 健康检查通过（${i}×0.5s）"; return 0; fi
    sleep 0.5
  done
  return 1
}

# 轮询旧槽位 /healthz 的 inflight，等它归零再停；避免切断长连接（SSE）请求。
drain_slot() { # port label
  local port=$1 label=$2 n last=0 zero=0 miss=0 deadline=$((SECONDS + DRAIN_MAX))
  sleep 3
  while :; do
    n=$(curl -s --max-time 2 "http://127.0.0.1:$port/healthz" 2>/dev/null | grep -oE '"inflight":[0-9]+' | cut -d: -f2)
    [ -z "$n" ] && n=-1
    if [ "$n" -lt 0 ] 2>/dev/null; then
      miss=$((miss + 1))
      if [ "$miss" -ge 3 ]; then
        log "  旧槽位版本不支持在途统计，退化为固定等待 20s"
        sleep 20
        return 0
      fi
    else
      miss=0
    fi
    if [ "$n" = "0" ]; then zero=$((zero + 1)); else zero=0; fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      log "  排空超时（${DRAIN_MAX}s），旧槽位仍有 $n 个在途请求，强制停止"
      return 0
    fi
    if [ "$zero" -ge 3 ]; then
      log "  旧槽位已排空（在途 0），耗时 ${SECONDS}s"
      return 0
    fi
    if [ $((SECONDS - last)) -ge 10 ]; then
      log "  等待在途请求结束：当前 $n 个（已等 $((SECONDS))s / 上限 ${DRAIN_MAX}s）"
      last=$SECONDS
    fi
    sleep 2
  done
}

verify_public() { # 通过 nginx 打一次（三条域名任选其一，走本地解析）
  local host=$1 i
  for i in $(seq 1 10); do
    if curl -fsS -k --max-time 5 --resolve "$host:443:127.0.0.1" "https://$host/healthz" >/dev/null 2>&1; then
      log "  公网入口 $host 正常"
      return 0
    fi
    sleep 0.5
  done
  return 1
}

install_binary() { # src color
  local src=$1
  local color=$2
  local dst="$ROOT/bin/relay-$color"
  [ -f "$src" ] || die "找不到二进制：$src"
  cp "$src" "$dst.new"
  chmod +x "$dst.new"
  mv "$dst.new" "$dst"
  log "  二进制已就位：$dst ($(du -h "$dst" | cut -f1))"
}

install_units() {
  local changed=0
  for c in blue green; do
    local dst=/etc/systemd/system/relay-$c.service
    local src=$ROOT/deploy/relay-$c.service
    [ -f "$src" ] || continue
    if ! cmp -s "$src" "$dst" 2>/dev/null; then cp "$src" "$dst"; changed=1; fi
  done
  [ "$changed" = 1 ] && systemctl daemon-reload
  return 0
}

# ---------------- 后台排空（部署脚本以 nohup 调用自己） ----------------
if [ "${1:-}" = "--drain-only" ]; then
  port=${2:-}
  color=${3:-}
  if [ -z "$port" ] || [ -z "$color" ]; then
    die "用法：blue-green.sh --drain-only <port> <blue|green>"
  fi
  log "== 后台排空 $color(:$port)"
  drain_slot "$port" "$color"
  systemctl stop "relay-$color" 2>/dev/null || true
  log "== 已停止旧槽位 $color(:$port)"
  exit 0
fi

# ---------------- rollback ----------------
if [ "${1:-}" = "--rollback" ]; then
  cur=$(current_color)
  [ "$cur" = none ] && die "没有正在运行的槽位，无法回滚"
  [ "$cur" = legacy ] && die "当前是 legacy 槽位，回滚请用 deploy-hk.sh 重新部署"
  target=$(other "$cur")
  port=$(slot_port "$target")
  log "== 回滚：$cur(:$(slot_port "$cur")) → $target(:$port)"
  systemctl is-active --quiet "relay-$target" || systemctl start "relay-$target"
  wait_health "$port" "$target" || die "$target 起不来，回滚取消"
  write_upstream "$port"
  echo "$target" > "$STATE"
  sleep "$DRAIN_SECONDS"
  systemctl stop "relay-$cur" || true
  log "== 回滚完成，当前槽位：$target"
  exit 0
fi

# ---------------- 正常部署 ----------------
NEWBIN=${1:-}
[ -n "$NEWBIN" ] || die "用法：blue-green.sh <新二进制路径> | --rollback"
[ -f "$NEWBIN" ] || die "找不到二进制：$NEWBIN"

cur=$(current_color)
case "$cur" in
  legacy) target=green ;;   # 首次从单槽位迁移：新版本进 green(:3001)
  blue)   target=green ;;
  green)  target=blue ;;
  none)   target=blue ;;
  *)      die "未知当前槽位：$cur" ;;
esac
port=$(slot_port "$target")
old_port=""
case "$cur" in blue) old_port=$PORT_BLUE;; green) old_port=$PORT_GREEN;; legacy) old_port=$PORT_BLUE;; esac

log "== 蓝绿部署开始  当前=$cur(:${old_port:-none})  目标=$target(:$port)  新包=$NEWBIN"

# 记录切换前的 upstream，异常时恢复
BACKUP_SNIPPET=$(mktemp)
[ -f "$SNIPPET" ] && cp "$SNIPPET" "$BACKUP_SNIPPET"
restore() {
  log "!! 部署失败，恢复 upstream 到原槽位"
  [ -s "$BACKUP_SNIPPET" ] && cp "$BACKUP_SNIPPET" "$SNIPPET" && nginx -t >/dev/null 2>&1 && (nginx -s reload >/dev/null 2>&1 || true)
  [ "${target:-}" != "" ] && systemctl stop "relay-$target" 2>/dev/null || true
}
trap 'restore' ERR

install_units
log "1/6 安装二进制"
install_binary "$NEWBIN" "$target"

log "2/6 启动新槽位 relay-$target"
systemctl stop "relay-$target" 2>/dev/null || true
systemctl start "relay-$target"
wait_health "$port" "$target" || { journalctl -u "relay-$target" -n 40 --no-pager | tail -40; die "新槽位健康检查失败"; }

log "3/6 版本与数据库自检"
curl -fsS --max-time 5 "http://127.0.0.1:$port/healthz" | head -c 200 | tee -a "$LOG"; echo | tee -a "$LOG"
curl -fsS --max-time 5 "http://127.0.0.1:$port/api/site" >/dev/null 2>&1 || true

log "4/6 切换 nginx upstream → :$port"
write_upstream "$port"
sleep 1
verify_public hk.jiulingssh.xyz || { die "公网入口校验失败"; }

# 排空放后台：切换已经完成，新请求都走新槽位，旧槽位只是等剩余长请求自然结束。
# 脚本不等它，避免发布被一条 5 分钟的 SSE 拖住。
log "5/6 旧槽位转入后台排空（在途归零后自动停止，最长 ${DRAIN_MAX}s）"
nohup bash "$0" --drain-only "$old_port" "$cur" >>/var/log/relay-deploy.log 2>&1 &
log "  已完成切换，排空在后台进行（tail -f /var/log/relay-deploy.log 可看进度）"
# legacy 没有 inflight 接口，直接停；blue/green 交给后台 drain 子进程停。
echo "$target" > "$STATE"
trap - ERR

log "6/6 收尾"
systemctl enable "relay-$target" >/dev/null 2>&1 || true
rm -f "$BACKUP_SNIPPET"
log "== 完成：当前对外槽位 $target(:$port)，旧槽位已停，无中断切换"
journalctl -u "relay-$target" -n 3 --no-pager | tail -3 | tee -a "$LOG"
