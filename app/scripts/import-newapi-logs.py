#!/usr/bin/env python3
"""把旧 new-api 的 logs 表导入 relay 的 logs 表。

用法（在香港机或本地都能跑）:
    python3 scripts/import-newapi-logs.py --csv legacy-logs.csv.gz --db data/relay.db [--dry-run]

要点：
- 旧库 quota 单位是 new-api 的 quota（500000 = 1 USD），relay 是 µ$（1 USD = 1e6），
  所以 cost = quota * 2。
- request_id 为空的老记录生成 `na-<id>`，已存在的跳过（幂等，可重复跑）。
- 割接时刻（--cutoff）之后的调用：当时旧站还在扣费，但 relay 的余额是割接前的快照，
  这批要补扣（users.balance / users.used_quota / tokens.used_quota），否则用户白嫖。
- type=1 是充值记录，relay 的 logs 没有这个类型，跳过（余额已随迁移落库）。
"""
import argparse
import csv
import gzip
import sqlite3
import sys
import time

# 旧库 logs 列顺序（导出时固定）
COLS = [
    'id', 'user_id', 'created_at', 'type', 'username', 'token_name', 'model_name',
    'quota', 'prompt_tokens', 'completion_tokens', 'use_time', 'is_stream',
    'channel_id', 'channel_name', 'token_id', 'group', 'ip', 'request_id', 'content',
]


def open_csv(path):
    if path.endswith('.gz'):
        return gzip.open(path, 'rt', encoding='utf-8', errors='replace')
    return open(path, 'r', encoding='utf-8', errors='replace')


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--csv', required=True)
    ap.add_argument('--db', required=True)
    ap.add_argument('--cutoff', type=int, default=1795482515,
                    help='割接时刻（epoch），之后的调用补扣余额')
    ap.add_argument('--batch', type=int, default=5000)
    ap.add_argument('--dry-run', action='store_true')
    ap.add_argument('--force', action='store_true', help='忽略「已导入」标记重新跑')
    args = ap.parse_args()

    db = sqlite3.connect(args.db, timeout=30)
    db.execute('PRAGMA journal_mode=WAL')
    db.execute('PRAGMA synchronous=NORMAL')
    db.execute('PRAGMA busy_timeout=10000')

    marker = db.execute("select value from options where key='migrate.newapi_logs'").fetchone()
    if marker and not args.force:
        print(f'已经导入过（{marker[0]}），跳过。要重跑加 --force')
        return

    exists = {r[0] for r in db.execute('select request_id from logs')}
    users = {r[0] for r in db.execute('select id from users')}
    tokens = {r[0] for r in db.execute('select id from tokens')}
    print(f'库里已有 {len(exists)} 条日志 / {len(users)} 用户 / {len(tokens)} 密钥')

    rows, skipped_dup, skipped_topup, skipped_nouser = [], 0, 0, 0
    total_cost = 0
    post_cost = 0
    post_rows = []

    t0 = time.time()
    with open_csv(args.csv) as fh:
        rd = csv.reader(fh)
        for rec in rd:
            if len(rec) != len(COLS):
                continue
            (oid, user_id, created_at, ltype, username, token_name, model_name, quota,
             ptok, ctok, use_time, is_stream, channel_id, channel_name, token_id,
             group, ip, request_id, content) = rec
            if ltype != '2':
                skipped_topup += 1
                continue
            user_id = int(user_id or 0)
            if user_id not in users:
                skipped_nouser += 1
                continue
            rid = request_id.strip() or f'na-{oid}'
            if rid in exists:
                skipped_dup += 1
                continue
            exists.add(rid)

            quota = int(quota or 0)
            cost = quota * 2
            total_cost += cost
            _ = content  # 备注信息，暂不落库
            created = int(created_at or 0)
            rows.append((
                rid, user_id, username, int(token_id or 0), token_name, int(channel_id or 0),
                channel_name, model_name, '', group,
                int(ptok or 0), int(ctok or 0), 0, 0, 0, cost,
                1 if is_stream not in ('', '0', 'None') else 0,
                0, int(use_time or 0) * 1000,
                1, '',          # 老库 type=2 都是成功调用，content 是备注（如 web_search 计费说明）
                ip, '', created,
            ))
            if created > args.cutoff:
                post_cost += cost
                post_rows.append((user_id, int(token_id or 0), cost))

    print(f'待导入 {len(rows)} 条 | 跳过 重复{skipped_dup} 充值{skipped_topup} 无用户{skipped_nouser}')
    print(f'导入金额合计 ${total_cost / 1_000_000:,.2f}，其中割接后 ${post_cost / 1_000_000:,.2f}（{len(post_rows)} 条需补扣）')

    if args.dry_run:
        print('dry-run，不写库')
        return

    sql = ('insert into logs (request_id,user_id,username,token_id,token_name,channel_id,'
           'channel_name,model,endpoint,"group",prompt_tokens,completion_tokens,'
           'cache_read_tokens,cache_write_tokens,image_count,cost,is_stream,first_token_ms,'
           'duration_ms,status,error,ip,user_agent,created_at) '
           'values (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)')

    db.execute('BEGIN')
    for i in range(0, len(rows), args.batch):
        db.executemany(sql, rows[i:i + args.batch])
        db.commit()
        db.execute('BEGIN')
        done = min(i + args.batch, len(rows))
        print(f'  已写入 {done}/{len(rows)}', flush=True)
    db.commit()

    # 割接后的调用补扣
    if post_rows:
        db.execute('BEGIN')
        for user_id, token_id, cost in post_rows:
            db.execute('update users set balance = balance - ?, used_balance = used_balance + ? where id = ?',
                       (cost, cost, user_id))
            if token_id in tokens:
                db.execute('update tokens set used_quota = used_quota + ? where id = ?', (cost, token_id))
        db.commit()
        print(f'已补扣 {len(post_rows)} 条，合计 ${post_cost / 1_000_000:.2f}')

    db.execute("insert or replace into options(key,value) values('migrate.newapi_logs',?)",
               (f'cutoff={args.cutoff};rows={len(rows)};cost={total_cost}',))
    db.commit()

    cnt, tot = db.execute('select count(*), sum(cost) from logs').fetchone()
    print(f'完成：logs 共 {cnt} 条，金额合计 ${(tot or 0) / 1_000_000:,.2f}，耗时 {time.time() - t0:.1f}s')


if __name__ == '__main__':
    sys.exit(main())
