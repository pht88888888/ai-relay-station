#!/usr/bin/env bash
# 异地备份：把本副本数据库、仓库快照、关键配置推到踏板机（hk2 <BACKUP_IP>）。
# 用途：本机整机/机房失联时，可在踏板机上把业务拉起来。
# 用法：bash ops/backup-offsite.sh [--db-only]
set -euo pipefail

HOST=${OFFSITE_HOST:-hk2}
DEST=${OFFSITE_DIR:-/root/relay-cloud-dr}
DB_DIR=${BACKUP_DIR:-/mnt/data/relay/backups}
KEEP_DB=${KEEP_DB:-30}      # 远端保留数据库份数（~100MB/份）
KEEP_META=${KEEP_META:-14}  # 远端保留配置/仓库快照份数
TS=$(date +%Y%m%d-%H%M%S)
DB_ONLY=0
[ "${1:-}" = "--db-only" ] && DB_ONLY=1

TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

log() { echo "[$(date '+%F %T')] $*"; }
die() { echo "!! $*" >&2; exit 1; }

# ---------- 0. 前置检查 ----------
ssh -o ConnectTimeout=10 -o BatchMode=yes "$HOST" true \
  || die "无法 SSH 到 $HOST（踏板机），先确认连通性"
ssh "$HOST" "mkdir -p '$DEST/db' '$DEST/meta' '$DEST/repo'"

# ---------- 1. 本地备份数据库（WAL 安全，自带完整性校验） ----------
LATEST=$(ls -1t "$DB_DIR"/relay-*.db.gz 2>/dev/null | head -1)
if [ -n "$LATEST" ] && [ -z "$(find "$LATEST" -mmin +90 2>/dev/null)" ]; then
  log "== 复用 90 分钟内的本地备份：$LATEST"
else
  log "== 本地数据库备份"
  BACKUP_DIR="$DB_DIR" KEEP=14 bash /mnt/data/relay-workspace/ops/backup-db.sh >/dev/null
  LATEST=$(ls -1t "$DB_DIR"/relay-*.db.gz 2>/dev/null | head -1)
fi
[ -n "$LATEST" ] || die "没有找到本地数据库备份"
log "   最新：$LATEST ($(du -h "$LATEST" | cut -f1))"

# ---------- 2. 仓库快照（git bundle，含全部历史，~9MB） ----------
if [ "$DB_ONLY" = 0 ]; then
  log "== 仓库快照"
  cd /mnt/data/relay-workspace
  git bundle create "$TMP/repo-$TS.bundle" --all >/dev/null 2>&1 \
    || die "git bundle 失败（工作区有未提交内容不影响，检查 .git）"
fi

# ---------- 3. 关键配置与凭据（root-only 600） ----------
if [ "$DB_ONLY" = 0 ]; then
  log "== 配置/凭据打包"
  FILES=()
  for f in /root/.upstream-creds.json /root/.pedal-cred /etc/nginx \
           /etc/letsencrypt \
           /etc/systemd/system/relay-cloud-blue.service \
           /etc/systemd/system/relay-cloud-green.service \
           /etc/systemd/system/relay-cloud-backup.service \
           /etc/systemd/system/relay-cloud-backup.timer \
           /etc/systemd/system/relay-cloud-smart-route.service \
           /etc/systemd/system/relay-cloud-smart-route.timer \
           /etc/systemd/system/relay-cloud-backup-offsite.service \
           /etc/systemd/system/relay-cloud-backup-offsite.timer \
           /root/.ssh/id_ed25519_hk2 /root/.ssh/id_ed25519_hk2.pub \
           /root/.ssh/config /root/.ssh/known_hosts \
           /mnt/data/relay/scripts /mnt/data/relay/deploy /mnt/data/relay-workspace/ops \
           /mnt/data/relay-workspace/docs; do
    [ -e "$f" ] && FILES+=("$f")
  done
  tar czf "$TMP/meta-$TS.tar.gz" -P --warning=no-file-changed "${FILES[@]}" 2>/dev/null || true
  chmod 600 "$TMP/meta-$TS.tar.gz"
fi

# ---------- 4. 传输 + 校验 ----------
log "== 上传"
rsync -az --partial --inplace "$LATEST" "$HOST:$DEST/db/"
if [ "$DB_ONLY" = 0 ]; then
  rsync -az --partial --inplace "$TMP/repo-$TS.bundle" "$HOST:$DEST/repo/"
  rsync -az --partial --inplace "$TMP/meta-$TS.tar.gz" "$HOST:$DEST/meta/"
fi

log "== 远端校验"
BASEDB=$(basename "$LATEST")
LOCAL_SUM=$(sha256sum "$LATEST" | awk '{print $1}')
REMOTE_SUM=$(ssh "$HOST" "sha256sum '$DEST/db/$BASEDB'" 2>/dev/null | awk '{print $1}')
[ "$LOCAL_SUM" = "$REMOTE_SUM" ] || die "数据库校验失败 local=$LOCAL_SUM remote=${REMOTE_SUM:-无}"
log "   $BASEDB sha256 ok"

if [ "$DB_ONLY" = 0 ]; then
  # 逐份精确校验（bundle/meta 分别在 repo/、meta/ 下）
  for pair in "repo:$TMP/repo-$TS.bundle" "meta:$TMP/meta-$TS.tar.gz"; do
    sub=${pair%%:*}; f=${pair#*:}; b=$(basename "$f")
    s1=$(sha256sum "$f" | awk '{print $1}')
    s2=$(ssh "$HOST" "sha256sum '$DEST/$sub/$b'" | awk '{print $1}')
    [ "$s1" = "$s2" ] || die "$b 校验失败"
    log "   $b sha256 ok"
  done
  # 远端至少能解开压缩（gzip 完整性）
  ssh "$HOST" "gzip -t '$DEST/db/$BASEDB' '$DEST/meta/meta-$TS.tar.gz'" \
    || die "远端 gzip -t 失败"
  log "   远端 gzip -t ok"
fi

# ---------- 5. 远端保留策略 ----------
ssh "$HOST" bash -s <<EOF
set -e
ls -1t '$DEST/db'/*.db.gz   2>/dev/null | tail -n +$((KEEP_DB+1))   | xargs -r rm -f
ls -1t '$DEST/meta'/*.tar.gz 2>/dev/null | tail -n +$((KEEP_META+1)) | xargs -r rm -f
ls -1t '$DEST/repo'/*.bundle 2>/dev/null | tail -n +$((KEEP_META+1)) | xargs -r rm -f
EOF

log "== 远端现状"
ssh "$HOST" "du -sh '$DEST'; ls -lh '$DEST/db' | tail -3; df -h '$DEST' | tail -1"
log "完成"
