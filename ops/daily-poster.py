#!/usr/bin/env python3
"""生成「海报风」日报（单文件 HTML，无外部依赖）。

用法：
  python3 ops/profit-report.py --date 2026-11-24 --json > /tmp/profit.json
  python3 ops/daily-poster.py --date 2026-11-24 --profit-json /tmp/profit.json \
      --out reports/2026-11-24-poster.html

口径：收入/请求/用户等展示净口径（剔除 user_id=1 站长自用）；
成本取 profit-report 的上游真实账单（同样剔除站长自用分摊）。
"""
import argparse
import json
import sqlite3
from datetime import datetime
from html import escape
from zoneinfo import ZoneInfo

TZ = ZoneInfo("Asia/Shanghai")
DB = "/mnt/data/relay/data/relay.db"


def load(day, window_where="created_at>=? and created_at<?"):
    d0 = datetime.strptime(day, "%Y-%m-%d").replace(tzinfo=TZ)
    start, end = int(d0.timestamp()), int(d0.timestamp()) + 86400
    db = sqlite3.connect(f"file:{DB}?mode=ro", uri=True)
    db.row_factory = sqlite3.Row

    def q(sql, *a):
        return [dict(r) for r in db.execute(sql, a).fetchall()]

    net = "user_id<>1 and "
    out = {"day": day}
    out["tot"] = q(
        f"select count(*) reqs, sum(case when status=1 then 1 else 0 end) ok,"
        f" sum(cost) rev, count(distinct user_id) users, sum(prompt_tokens) pt,"
        f" sum(completion_tokens) ct, sum(cache_read_tokens) crt, sum(image_count) imgs,"
        f" sum(case when is_stream=1 then 1 else 0 end) streams"
        f" from logs where {net}{window_where}", start, end)[0]
    out["boss"] = q(
        f"select count(*) reqs, sum(cost) rev from logs where user_id=1 and {window_where}",
        start, end)[0]
    out["bymodel"] = q(
        f"select model, count(*) reqs, sum(cost) rev from logs where {net}{window_where}"
        f" group by model order by rev desc limit 6", start, end)
    out["bygroup"] = q(
        f"select \"group\" g, count(*) reqs, sum(cost) rev from logs where {net}{window_where}"
        f" group by g order by rev desc limit 6", start, end)
    out["bychan"] = q(
        f"select case when channel_name='' then '其他/未标记' else channel_name end ch,"
        f" count(*) reqs, sum(cost) rev from logs where {net}{window_where}"
        f" group by ch order by rev desc limit 6", start, end)
    hourly = [0] * 24
    for r in q(f"select cast(strftime('%H',created_at,'unixepoch','+8 hours') as int) h,"
               f" count(*) n from logs where {net}{window_where} group by h", start, end):
        hourly[r["h"]] = r["n"]
    out["hourly"] = hourly
    out["topusers"] = q(
        f"select username, count(*) reqs, sum(cost) rev from logs where {net}{window_where}"
        f" group by user_id order by rev desc limit 6", start, end)
    out["fail"] = q(
        f"select case when error like '%context canceled%' then '客户端中断'"
        f" when error like '%没有可用渠道%' or error like '%No available%' then '无可用渠道'"
        f" when error like '%upstream 4%' then '上游 4xx'"
        f" when error like '%upstream 5%' then '上游 5xx'"
        f" else '其他' end e, count(*) n"
        f" from logs where status!=1 and {window_where} group by e order by n desc", start, end)
    out["cache"] = q(
        f"select sum(cache_read_tokens) crt, sum(cache_read_tokens+prompt_tokens) tot"
        f" from logs where {net}{window_where}", start, end)[0]
    out["lat"] = q(
        f"select avg(first_token_ms) ft, avg(duration_ms) du, count(*) n"
        f" from logs where status=1 and is_stream=1 and first_token_ms>0 and {net}{window_where}",
        start, end)[0]
    out["newusers"] = q("select count(*) n from users where created_at>=? and created_at<?",
                        start, end)[0]
    out["redeem"] = q("select count(*) n, sum(amount) amt from redemptions"
                      " where redeemed_at>=? and redeemed_at<?", start, end)[0]
    out["channels"] = q("select count(*) n from channels where status=1")[0]
    out["models"] = q("select count(*) n from models where enabled=1")[0]
    return out


def usd(x):
    return "${:,.2f}".format(x)


def compact(n):
    if n >= 1e9:
        return "{:.2f}B".format(n / 1e9)
    if n >= 1e6:
        return "{:.1f}M".format(n / 1e6)
    if n >= 1e3:
        return "{:.1f}K".format(n / 1e3)
    return str(int(n))


def pct(x):
    return "{:.1f}%".format(x * 100)


def esc(s):
    return escape(str(s))


def bar_row(label, value, maxv, sub, color):
    width = max(2.0, value / maxv * 100) if maxv else 2.0
    return f"""
      <div class="row">
        <div class="row-head"><span class="row-label">{esc(label)}</span><span class="row-sub">{esc(sub)}</span></div>
        <div class="track"><div class="fill" style="width:{width:.1f}%;background:{color}"></div></div>
      </div>"""


def build(day, st, profit):
    tok = st["tot"]
    boss = st["boss"]
    gross_rev = profit.get("gross_revenue", 0)
    boss_rev = profit.get("boss_revenue", 0)
    net_rev = gross_rev - boss_rev
    net_cost = sum(profit.get("gross_cost_by_provider", {}).values()) - profit.get("self_cost", 0)
    profit_usd = net_rev - net_cost
    margin = profit_usd / net_rev if net_rev else 0
    ok_rate = tok["ok"] / tok["reqs"] if tok["reqs"] else 0
    cache_rate = (st["cache"]["crt"] or 0) / (st["cache"]["tot"] or 1)
    prompt_b = (tok["pt"] or 0) / 1e9
    completions_m = (tok["ct"] or 0) / 1e6
    hourly = st["hourly"]
    hmax = max(hourly) or 1
    hours = "".join(
        f'<div class="hbar" style="height:{max(3, h / hmax * 100):.1f}%" title="{i}时 {h} 次"></div>'
        for i, h in enumerate(hourly))
    hlabels = "".join(f"<span>{i}</span>" for i in (0, 6, 12, 18, 23))

    models = st["bymodel"]
    mmax = max((m["rev"] or 0) for m in models) if models else 1
    model_bars = "".join(
        bar_row(m["model"], m["rev"] or 0, mmax,
                f"{usd((m['rev'] or 0) / 1e6)} · {m['reqs']:,} 次",
                "linear-gradient(90deg,#5eead4,#38bdf8)")
        for m in models)

    chans = st["bychan"]
    cmax = max((c["rev"] or 0) for c in chans) if chans else 1
    chan_bars = "".join(
        bar_row(c["ch"], c["rev"] or 0, cmax,
                f"{usd((c['rev'] or 0) / 1e6)} · {c['reqs']:,} 次",
                "linear-gradient(90deg,#fbbf24,#fb7185)")
        for c in chans)
    peak_h = max(range(24), key=lambda i: hourly[i])
    peak_n = hourly[peak_h]

    groups = st["bygroup"]
    gmax = max((g["rev"] or 0) for g in groups) if groups else 1
    group_bars = "".join(
        bar_row(g["g"] or "未分组", g["rev"] or 0, gmax,
                f"{usd((g['rev'] or 0) / 1e6)} · {pct((g['rev'] or 0) / max(net_rev * 1e6, 1))}",
                "linear-gradient(90deg,#a78bfa,#f472b6)")
        for g in groups)

    users = st["topusers"]
    umax = max((u["rev"] or 0) for u in users) if users else 1
    user_rows = "".join(f"""
      <div class="user">
        <div class="user-rank">{i + 1:02d}</div>
        <div class="user-main">
          <div class="user-name">{esc(u['username'])}</div>
          <div class="user-meta">{u['reqs']:,} 次请求</div>
        </div>
        <div class="user-rev">{usd((u['rev'] or 0) / 1e6)}</div>
      </div>
      <div class="track slim"><div class="fill" style="width:{max(3,(u['rev'] or 0)/umax*100):.1f}%;background:linear-gradient(90deg,#fbbf24,#fb7185)"></div></div>"""
        for i, u in enumerate(users))

    fails = st["fail"]
    fail_total = sum(f["n"] for f in fails)
    fail_rows = " · ".join(f"{f['e']} {f['n']}" for f in fails[:4]) or "无"

    imgs = tok["imgs"] or 0
    streams = tok["streams"] or 0
    newusers = st["newusers"]["n"]
    redeem = st["redeem"]

    return f"""<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>啾灵日报 · {day}</title>
<style>
  :root{{
    --ink:#05070d; --card:rgba(255,255,255,.035); --line:rgba(255,255,255,.10);
    --muted:rgba(226,232,240,.55); --text:#eef2f7;
    --cyan:#5eead4; --blue:#38bdf8; --violet:#a78bfa; --pink:#f472b6;
    --gold:#fbbf24; --rose:#fb7185;
  }}
  *{{box-sizing:border-box;margin:0;padding:0}}
  body{{
    background:var(--ink); color:var(--text);
    font-family:"PingFang SC","Hiragino Sans GB","Microsoft YaHei",system-ui,-apple-system,sans-serif;
    -webkit-font-smoothing:antialiased; min-height:100vh; padding:28px 14px 40px;
    display:flex; justify-content:center;
  }}
  .poster{{
    position:relative; width:100%; max-width:760px; overflow:hidden; border-radius:28px;
    border:1px solid var(--line); padding:34px 26px 26px;
    background:
      radial-gradient(900px 420px at 12% -6%, rgba(56,189,248,.20), transparent 62%),
      radial-gradient(720px 380px at 92% 4%, rgba(167,139,250,.18), transparent 60%),
      radial-gradient(760px 420px at 50% 108%, rgba(94,234,212,.10), transparent 62%),
      linear-gradient(180deg,#080b12,#04060b 62%);
    box-shadow:0 40px 120px rgba(0,0,0,.65), inset 0 1px 0 rgba(255,255,255,.06);
  }}
  .poster::before{{
    content:""; position:absolute; inset:0; pointer-events:none; opacity:.5;
    background-image:linear-gradient(rgba(255,255,255,.045) 1px,transparent 1px),
      linear-gradient(90deg,rgba(255,255,255,.045) 1px,transparent 1px);
    background-size:56px 56px; mask-image:radial-gradient(700px 520px at 50% 0%,#000 0%,transparent 78%);
  }}
  .ghost{{
    position:absolute; right:-18px; top:-34px; font-size:300px; font-weight:900; line-height:.8;
    letter-spacing:-.08em; color:transparent;
    -webkit-text-stroke:1px rgba(255,255,255,.07); pointer-events:none; user-select:none;
  }}
  .top{{position:relative; display:flex; justify-content:space-between; align-items:flex-start; gap:12px}}
  .brand{{display:flex; align-items:center; gap:10px; font-size:12px; letter-spacing:.34em; color:var(--muted)}}
  .dot{{width:7px;height:7px;border-radius:50%;background:var(--cyan);box-shadow:0 0 14px var(--cyan)}}
  .edition{{font-size:11px; letter-spacing:.28em; color:var(--muted); text-transform:uppercase}}
  h1{{
    position:relative; margin:26px 0 4px; font-size:clamp(44px,11vw,74px); line-height:.92;
    font-weight:900; letter-spacing:-.045em;
    background:linear-gradient(96deg,#fff 0%,#cfe9ff 38%,#8ee7ff 70%,#c4b5fd 100%);
    -webkit-background-clip:text; background-clip:text; color:transparent;
  }}
  .tagline{{position:relative; margin-top:10px; font-size:13px; letter-spacing:.18em; color:var(--muted)}}
  .heroes{{
    position:relative; display:grid; grid-template-columns:1.35fr 1fr 1fr; gap:10px; margin:26px 0 0;
  }}
  .hero{{
    border:1px solid var(--line); border-radius:18px; padding:16px 14px 14px; background:var(--card);
    backdrop-filter:blur(6px);
  }}
  .hero .k{{font-size:11px; letter-spacing:.22em; color:var(--muted); margin-bottom:10px}}
  .hero .v{{font-size:clamp(24px,6.4vw,34px); font-weight:900; letter-spacing:-.03em; font-variant-numeric:tabular-nums}}
  .hero .v small{{font-size:.52em; font-weight:700; color:var(--muted); letter-spacing:0}}
  .hero.accent .v{{background:linear-gradient(96deg,#5eead4,#38bdf8 60%,#a78bfa);-webkit-background-clip:text;background-clip:text;color:transparent}}
  section{{position:relative; margin-top:30px}}
  .sec-head{{display:flex; align-items:baseline; gap:10px; margin-bottom:14px}}
  .sec-no{{font-size:11px; letter-spacing:.2em; color:rgba(148,163,184,.8); font-variant-numeric:tabular-nums}}
  .sec-title{{font-size:13px; letter-spacing:.3em; color:#cbd5e1}}
  .sec-line{{flex:1; height:1px; background:linear-gradient(90deg,var(--line),transparent)}}
  .profit{{border:1px solid var(--line); border-radius:20px; padding:20px 18px; background:var(--card)}}
  .profit-big{{display:flex; align-items:flex-end; justify-content:space-between; gap:10px; flex-wrap:wrap}}
  .profit-big .num{{font-size:clamp(34px,9vw,48px); font-weight:900; letter-spacing:-.04em; font-variant-numeric:tabular-nums;
    background:linear-gradient(96deg,#5eead4,#38bdf8);-webkit-background-clip:text;background-clip:text;color:transparent}}
  .profit-big .rate{{font-size:12px; letter-spacing:.14em; color:var(--cyan); border:1px solid rgba(94,234,212,.35);
    border-radius:999px; padding:6px 12px; background:rgba(94,234,212,.08)}}
  .split{{display:grid; grid-template-columns:repeat(3,1fr); gap:10px; margin-top:18px}}
  .split div{{border-top:1px solid var(--line); padding-top:10px}}
  .split .k{{font-size:10px; letter-spacing:.18em; color:var(--muted); margin-bottom:6px}}
  .split .v{{font-size:15px; font-weight:800; font-variant-numeric:tabular-nums}}
  .split .v.neg{{color:#fca5a5}}
  .meter{{margin-top:16px; height:9px; border-radius:99px; background:rgba(255,255,255,.08); overflow:hidden}}
  .meter i{{display:block; height:100%; width:{margin * 100:.1f}%; border-radius:99px;
    background:linear-gradient(90deg,#5eead4,#38bdf8 55%,#a78bfa)}}
  .meter-cap{{margin-top:8px; font-size:11px; letter-spacing:.12em; color:var(--muted)}}
  .stats3{{display:grid; grid-template-columns:repeat(3,1fr); gap:10px}}
  .stat{{border:1px solid var(--line); border-radius:16px; padding:14px; background:var(--card)}}
  .stat .k{{font-size:10px; letter-spacing:.18em; color:var(--muted); margin-bottom:8px}}
  .stat .v{{font-size:clamp(18px,4.6vw,23px); font-weight:900; font-variant-numeric:tabular-nums; letter-spacing:-.02em}}
  .stat .s{{margin-top:6px; font-size:10.5px; color:var(--muted); letter-spacing:.06em}}
  .row{{margin:11px 0 13px}}
  .row-head{{display:flex; justify-content:space-between; gap:8px; margin-bottom:7px; font-size:12px}}
  .row-label{{color:#e2e8f0; font-weight:700; letter-spacing:.02em; overflow:hidden; text-overflow:ellipsis; white-space:nowrap}}
  .row-sub{{color:var(--muted); font-variant-numeric:tabular-nums; white-space:nowrap; font-size:11px}}
  .track{{height:8px; border-radius:99px; background:rgba(255,255,255,.07); overflow:hidden}}
  .track.slim{{height:4px; margin:-2px 0 12px}}
  .fill{{height:100%; border-radius:99px; box-shadow:0 0 18px rgba(56,189,248,.25)}}
  .chart{{border:1px solid var(--line); border-radius:18px; background:var(--card); padding:16px 14px 10px}}
  .bars{{display:flex; align-items:flex-end; gap:3px; height:96px}}
  .hbar{{flex:1; border-radius:3px 3px 0 0; background:linear-gradient(180deg,rgba(94,234,212,.95),rgba(56,189,248,.42));
    box-shadow:0 -2px 14px rgba(56,189,248,.18)}}
  .hlabels{{display:flex; justify-content:space-between; margin-top:9px; font-size:10px; color:var(--muted);
    letter-spacing:.16em; font-variant-numeric:tabular-nums}}
  .chart-cap{{margin-top:10px; padding-top:9px; border-top:1px dashed rgba(255,255,255,.08);
    font-size:10.5px; letter-spacing:.1em; color:var(--muted)}}
  .user{{display:flex; align-items:center; gap:12px; padding-top:10px}}
  .user-rank{{width:30px; font-size:11px; color:var(--muted); font-variant-numeric:tabular-nums; letter-spacing:.1em}}
  .user-main{{flex:1; min-width:0}}
  .user-name{{font-size:13.5px; font-weight:800; overflow:hidden; text-overflow:ellipsis; white-space:nowrap}}
  .user-meta{{font-size:10.5px; color:var(--muted); margin-top:3px}}
  .user-rev{{font-size:13px; font-weight:800; font-variant-numeric:tabular-nums; color:#fde68a}}
  .badges{{display:flex; flex-wrap:wrap; gap:8px; margin-top:16px}}
  .badge{{font-size:10.5px; letter-spacing:.12em; color:#cbd5e1; border:1px solid var(--line);
    border-radius:999px; padding:6px 11px; background:rgba(255,255,255,.03)}}
  .foot{{position:relative; margin-top:28px; padding-top:16px; border-top:1px solid var(--line);
    display:flex; justify-content:space-between; gap:10px; align-items:flex-end; flex-wrap:wrap}}
  .foot .sig{{font-size:10.5px; letter-spacing:.22em; color:var(--muted)}}
  .foot .note{{font-size:10px; color:rgba(148,163,184,.6); margin-top:8px; letter-spacing:.04em; line-height:1.6}}
  .barcode{{display:flex; gap:2px; align-items:flex-end; height:22px; opacity:.55}}
  .barcode i{{display:block; width:2px; background:rgba(226,232,240,.75)}}
  @media (max-width:560px){{
    .poster{{padding:26px 16px 20px; border-radius:22px}}
    .heroes{{grid-template-columns:1fr 1fr}}
    .hero:first-child{{grid-column:1 / -1}}
    .stats3{{grid-template-columns:1fr 1fr}}
    .split{{grid-template-columns:1fr 1fr}}
  }}
</style>
</head>
<body>
<div class="poster">
  <div class="ghost">24</div>
  <div class="top">
    <div class="brand"><span class="dot"></span>啾灵 · 中转站</div>
    <div class="edition">Daily Report / No.{day.replace('-', '')}</div>
  </div>
  <h1>{day.replace('-', '.')}</h1>
  <div class="tagline">一天结束了 · 这是今天的账</div>

  <div class="heroes">
    <div class="hero accent">
      <div class="k">净收入</div>
      <div class="v">{usd(net_rev)}</div>
    </div>
    <div class="hero">
      <div class="k">请求</div>
      <div class="v">{tok['reqs']:,}</div>
    </div>
    <div class="hero">
      <div class="k">活跃用户</div>
      <div class="v">{tok['users']}</div>
    </div>
  </div>

  <section>
    <div class="sec-head"><span class="sec-no">01</span><span class="sec-title">毛利对账</span><span class="sec-line"></span></div>
    <div class="profit">
      <div class="profit-big">
        <div class="num">{usd(profit_usd)}</div>
        <div class="rate">毛利率 {pct(margin)}</div>
      </div>
      <div class="split">
        <div><div class="k">毛收入</div><div class="v">{usd(gross_rev)}</div></div>
        <div><div class="k">站长自用</div><div class="v neg">−{usd(boss_rev)}</div></div>
        <div><div class="k">上游成本</div><div class="v neg">−{usd(net_cost)}</div></div>
      </div>
      <div class="meter"><i></i></div>
      <div class="meter-cap">成本占收入 {pct(net_cost / net_rev if net_rev else 0)} · 已对账 bingshan + claudex</div>
    </div>
  </section>

  <section>
    <div class="sec-head"><span class="sec-no">02</span><span class="sec-title">吞吐</span><span class="sec-line"></span></div>
    <div class="stats3">
      <div class="stat"><div class="k">输入 token</div><div class="v">{compact(tok['pt'] or 0)}</div><div class="s">含缓存命中 {compact(tok['crt'] or 0)}</div></div>
      <div class="stat"><div class="k">输出 token</div><div class="v">{compact(tok['ct'] or 0)}</div><div class="s">平均 {usd(net_rev / max(tok['reqs'], 1))}/请求</div></div>
      <div class="stat"><div class="k">缓存命中</div><div class="v">{pct(cache_rate)}</div><div class="s">省下的都是利润</div></div>
      <div class="stat"><div class="k">流式请求</div><div class="v">{streams:,}</div><div class="s">{pct(streams / max(tok['reqs'], 1))} 的请求</div></div>
      <div class="stat"><div class="k">出图</div><div class="v">{imgs} 张</div><div class="s">gpt-image 系列</div></div>
      <div class="stat"><div class="k">成功率</div><div class="v">{pct(ok_rate)}</div><div class="s">失败 {tok['reqs'] - tok['ok']} 次</div></div>
    </div>
  </section>

  <section>
    <div class="sec-head"><span class="sec-no">03</span><span class="sec-title">按小时活跃</span><span class="sec-line"></span></div>
    <div class="chart">
      <div class="bars">{hours}</div>
      <div class="hlabels">{hlabels}</div>
      <div class="chart-cap">峰值 {peak_h:02d}:00 · {peak_n:,} 次请求</div>
    </div>
  </section>

  <section>
    <div class="sec-head"><span class="sec-no">04</span><span class="sec-title">模型收入 Top</span><span class="sec-line"></span></div>
    {model_bars}
  </section>

  <section>
    <div class="sec-head"><span class="sec-no">05</span><span class="sec-title">分组贡献</span><span class="sec-line"></span></div>
    {group_bars}
  </section>

  <section>
    <div class="sec-head"><span class="sec-no">06</span><span class="sec-title">渠道流水 Top</span><span class="sec-line"></span></div>
    {chan_bars}
  </section>

  <section>
    <div class="sec-head"><span class="sec-no">07</span><span class="sec-title">氪金用户</span><span class="sec-line"></span></div>
    {user_rows}
  </section>

  <div class="badges">
    <span class="badge">新增用户 {newusers}</span>
    <span class="badge">兑换 {redeem['n'] or 0} 张 · {usd((redeem['amt'] or 0) / 1e6)}</span>
    <span class="badge">渠道 {st['channels']['n']}</span>
    <span class="badge">模型 {st['models']['n']}</span>
    <span class="badge">首字 {st['lat']['ft'] and '{:.1f}'.format(st['lat']['ft'] / 1000)}s · 均耗 {st['lat']['du'] and '{:.1f}'.format(st['lat']['du'] / 1000)}s</span>
  </div>

  <div class="foot">
    <div>
      <div class="sig">啾灵 · RELAY / {day}</div>
      <div class="note">失败明细：{fail_rows}（共 {fail_total} 次）<br>
      口径：除「毛收入 / 站长自用」外均为净口径（剔除站长自用）。<br>
      注：niucodes / claudecodes 上游账单因并发登录限制暂未取到，成本为已对账渠道口径。</div>
    </div>
    <div class="barcode">{''.join('<i style="height:{}px"></i>'.format(h) for h in [22,14,8,18,11,22,6,16,20,9,13,22,7,17,12,21,8,15])}</div>
  </div>
</div>
</body>
</html>
"""


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--date", required=True)
    ap.add_argument("--profit-json", default="")
    ap.add_argument("--out", default="")
    a = ap.parse_args()
    st = load(a.date)
    profit = {}
    if a.profit_json:
        with open(a.profit_json) as f:
            profit = json.load(f)
    html = build(a.date, st, profit)
    out = a.out or f"reports/{a.date}-poster.html"
    with open(out, "w") as f:
        f.write(html)
    print(out)


if __name__ == "__main__":
    main()
