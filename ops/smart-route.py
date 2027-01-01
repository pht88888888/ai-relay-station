#!/usr/bin/env python3
"""按线路丢包自动切换 bingshan 渠道走「直连」还是「踏板」。

优先直连策略（2026-12-26 老大拍板）：直连健康就走直连。
  - 健康 = 丢包 <= 10%（踏板还要 我们→踏板 <= 25%）
  - 直连健康 → 直连（踏板绕 hk198，大请求体上传抖动大、首字慢）
  - 直连不健康、踏板健康 → 踏板；两条都不健康 → 保持当前
带 5 分钟防抖：切换后 5 分钟内不再翻。
"""
import json, os, sqlite3, time

DB = "/mnt/data/relay/data/relay.db"
STATE = "/mnt/data/relay/state/smart-route.json"
LOG = "/var/log/relay-cloud-route.log"
WINDOW = 600
COOLDOWN = 300
MAX_LOSS = 10.0     # 任一段丢包 >10% 视为该线路不健康
HOP_MAX = 25.0      # 我们→踏板 超过 25% 视为踏板不可达


def log(msg):
    with open(LOG, "a") as f:
        f.write(f"[{time.strftime('%F %T')}] {msg}\n")


def loss(con, target):
    since = int(time.time()) - WINDOW
    rows = con.execute(
        "select sent, recv from net_probes where target=? and ts>=?", (target, since)).fetchall()
    sent = sum(r[0] for r in rows)
    recv = sum(r[1] for r in rows)
    if sent == 0 or len(rows) < 2:
        return None
    return (sent - recv) / sent * 100


def chan_rows(con):
    return con.execute(
        "select id, setting from channels where status=1 and base_url like '%bingshan%'").fetchall()


def mode_of(rows):
    return any(json.loads(s or '{}').get('proxy') for _, s in rows)


def apply(con, proxy):
    for cid, s in chan_rows(con):
        d = json.loads(s or '{}')
        if proxy:
            d['proxy'] = proxy
        else:
            d.pop('proxy', None)
        con.execute("update channels set setting=? where id=?", (json.dumps(d, ensure_ascii=False), cid))
    con.commit()


def main():
    con = sqlite3.connect(DB)
    direct = loss(con, "直连上游")
    pedal = loss(con, "踏板→上游")
    hop = loss(con, "我们→踏板")
    rows = chan_rows(con)
    cur = "踏板" if mode_of(rows) else "直连"
    snapshot = {"mode": cur, "direct_loss": None if direct is None else round(direct, 1),
                "pedal_loss": None if pedal is None else round(pedal, 1),
                "hop_loss": None if hop is None else round(hop, 1), "at": int(time.time())}
    if direct is None:
        json.dump(snapshot, open(STATE, "w"))
        return

    def ok_direct():
        return direct is not None and direct <= MAX_LOSS

    def ok_pedal():
        if pedal is None or pedal > MAX_LOSS:
            return False
        return hop is None or hop <= HOP_MAX

    # 优先直连：直连健康就走直连，坏了才用踏板兜底
    if ok_direct():
        want = "直连"
    elif ok_pedal():
        want = "踏板"
    else:
        want = cur

    if want == cur:
        try:
            prev = json.load(open(STATE))
            if prev.get("changed_at"):
                snapshot["changed_at"] = prev["changed_at"]
        except Exception:
            pass
        json.dump(snapshot, open(STATE, "w"))
        return

    st = {}
    if os.path.exists(STATE):
        try:
            st = json.load(open(STATE))
        except Exception:
            st = {}
    if time.time() - st.get("changed_at", 0) < COOLDOWN:
        return

    proxy = None
    if want == "踏板":
        proxy = con.execute("select value from options where key='net.pedal_proxy'").fetchone()[0]
    apply(con, proxy)
    st = {"mode": want, "changed_at": int(time.time()),
          "direct_loss": round(direct, 1), "pedal_loss": None if pedal is None else round(pedal, 1),
          "hop_loss": None if hop is None else round(hop, 1)}
    json.dump(st, open(STATE, "w"))
    log(f"切换 {cur} → {want}（直连 {direct:.1f}% / 踏板 {pedal if pedal is None else round(pedal,1)}% / 我们→踏板 {hop}%）")


if __name__ == "__main__":
    main()
