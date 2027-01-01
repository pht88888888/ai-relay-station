#!/usr/bin/env bash
# 查看本地 + 异地备份的新鲜度，异常时退出码 1。
set -euo pipefail

HOST=${OFFSITE_HOST:-hk2}
DEST=${OFFSITE_DIR:-/root/relay-cloud-dr}
WARN_H=${WARN_H:-30}   # 超过多少小时算过期

echo "== 本地 /mnt/data/relay/backups"
ls -1t /mnt/data/relay/backups/relay-*.db.gz 2>/dev/null | head -3

echo "== 异地 $HOST:$DEST"
ssh -o ConnectTimeout=10 -o BatchMode=yes "$HOST" \
  "ls -1t '$DEST/db'/*.db.gz 2>/dev/null | head -3; echo '-- 用量'; du -sh '$DEST'; df -h '$DEST' | tail -1"

newest=$(ssh -o ConnectTimeout=10 -o BatchMode=yes "$HOST" "ls -1t '$DEST/db'/*.db.gz 2>/dev/null | head -1")
[ -n "$newest" ] || { echo "!! 异地没有任何数据库备份"; exit 1; }
mtime=$(ssh "$HOST" "stat -c %Y '$newest'")
age_h=$(( ($(date +%s) - mtime) / 3600 ))
echo "== 最新异地备份：$(basename "$newest")，${age_h} 小时前"
if [ "$age_h" -gt "$WARN_H" ]; then
  echo "!! 异地备份已过期（> ${WARN_H}h），检查 relay-cloud-backup-offsite.timer"
  exit 1
fi
echo "OK"
