#!/usr/bin/env bash
# 备份副本数据库：sqlite3 .backup（WAL 安全）→ 完整性校验 → gzip → 保留 14 份
set -euo pipefail

DB=/mnt/data/relay/data/relay.db
DEST=${BACKUP_DIR:-/mnt/data/relay/backups}
KEEP=${KEEP:-14}
TS=$(date +%Y%m%d-%H%M%S)
OUT="$DEST/relay-$TS.db"

mkdir -p "$DEST"
[ -f "$DB" ] || { echo "数据库不存在：$DB" >&2; exit 1; }

echo "== 备份 $DB → $OUT"
sqlite3 "$DB" ".backup '$OUT'"
chmod 600 "$OUT"

ic=$(sqlite3 "$OUT" 'pragma integrity_check;')
if [ "$ic" != "ok" ]; then
  echo "完整性校验失败：$ic" >&2
  rm -f "$OUT"
  exit 1
fi
sz=$(du -h "$OUT" | cut -f1)
gzip -9 "$OUT"
echo "== 完成：$OUT.gz ($sz)"

# 保留最近 KEEP 份
ls -1t "$DEST"/relay-*.db.gz 2>/dev/null | tail -n +$((KEEP+1)) | while read -r f; do
  echo "  清理旧备份 $f"
  rm -f "$f"
done

ls -lh "$DEST" | tail -5
