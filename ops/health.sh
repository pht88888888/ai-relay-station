#!/usr/bin/env bash
# 健康检查：当前槽位/公网/配置一致性/数据库/磁盘
set -uo pipefail

ok=0; bad=0
say() { printf '%-46s %s\n' "$1" "$2"; }
pass() { say "$1" "OK   $2"; ok=$((ok+1)); }
fail() { say "$1" "FAIL $2"; bad=$((bad+1)); }
skip() { say "$1" "$2"; }

active=$(cat /mnt/data/relay/state/active 2>/dev/null || echo '?')
case "$active" in
  blue)  act_port=3100 ;;
  green) act_port=3101 ;;
  *)     act_port="" ;;
esac

# 1) 槽位端口：当前槽位必须健康，另一个没跑不算错
for c in 3100 3101; do
  body=$(curl -fsS --max-time 3 "http://127.0.0.1:$c/healthz" 2>/dev/null || true)
  if [ "$c" = "${act_port:-}" ]; then
    [ -n "$body" ] && pass "本机 :$c /healthz（当前槽位）" "$(echo "$body" | head -c 110)" || fail "本机 :$c /healthz（当前槽位）" "无响应"
  elif [ -n "$body" ]; then
    fail "本机 :$c /healthz（非当前槽位）" "不应在跑（旧槽位泄漏？）"
  else
    skip "本机 :$c" "槽位未运行（正常）"
  fi
done

# 2) 公网
body=$(curl -fsS --max-time 8 https://api.jiuling.cloud/healthz 2>/dev/null || true)
[ -n "$body" ] && pass "公网 api.jiuling.cloud" "$(echo "$body" | head -c 100)" || fail "公网 api.jiuling.cloud" "无响应"

# 3) 槽位一致性
up=$(grep -oE '127\.0\.0\.1:[0-9]+' /etc/nginx/snippets/relay-cloud-upstream.conf 2>/dev/null | head -1)
case "$active" in blue) want=127.0.0.1:3100 ;; green) want=127.0.0.1:3101 ;; *) want="" ;; esac
if [ "$up" = "$want" ]; then pass "槽位一致性" "active=$active upstream=$up"; else fail "槽位一致性" "active=$active upstream=${up:-无}"; fi

# 4) 进程
n=0
for u in relay-cloud-blue relay-cloud-green; do
  st=$(systemctl is-active "$u" 2>/dev/null || true)
  say "systemd $u" "$st"
  [ "$st" = active ] && n=$((n+1))
done
[ "$n" = 1 ] && pass "单槽位运行" "只有 1 个 active" || fail "单槽位运行" "$n 个 active（旧槽位泄漏？看 /var/log/relay-cloud-deploy.log）"

# 5) 数据库
db=/mnt/data/relay/data/relay.db
if [ -f "$db" ]; then
  ic=$(sqlite3 "$db" 'pragma quick_check;' 2>/dev/null || echo err)
  sz=$(du -h "$db" | cut -f1)
  [ "$ic" = ok ] && pass "数据库" "$sz quick_check=$ic" || fail "数据库" "quick_check=$ic"
else
  fail "数据库" "不存在"
fi

# 6) 磁盘
avail=$(df -Pk /mnt/data | awk 'NR==2{print $4}')
[ "${avail:-0}" -gt 5242880 ] && pass "数据盘剩余" "$(df -h /mnt/data | awk 'NR==2{print $4}')" || fail "数据盘剩余" "$(df -h /mnt/data | awk 'NR==2{print $4}')"

# 7) 今日请求量 / 近 5 分钟失败
n=$(sqlite3 -readonly "$db" "select count(*) from logs where created_at>=strftime('%s','now','start of day','+8 hours','-8 hours');" 2>/dev/null || echo '?')
say "今日请求数" "$n"
n=$(sqlite3 -readonly "$db" "select count(*) from logs where status!=1 and created_at>strftime('%s','now')-300;" 2>/dev/null || echo '?')
say "近 5 分钟失败" "$n"

echo
echo "通过 $ok 项，失败 $bad 项"
exit $([ "$bad" -eq 0 ] && echo 0 || echo 1)
