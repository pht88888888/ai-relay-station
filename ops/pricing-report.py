#!/usr/bin/env python3
"""生成「上游成本 / 现行售价 / 毛利率」报表（单文件 HTML，手机友好）。

数据来源（生成时实时拉取，不写死）：
  - bingshan：登录 → keys → 每组 /v1/models（列表价）→ /groups/rates（站长专属倍率）
  - 本机 SQLite：channels（分组↔key）、models（我们的模型价）、groups（我方倍率）

用法：
  python3 ops/pricing-report.py            # 生成并发布到 http://<IP>:8088/<TOKEN>.html
  python3 ops/pricing-report.py --no-publish   # 只生成 reports/pricing.html

注意：专属倍率是 bingshan 给站长账号的折扣倍率（/api/v1/groups/rates），
不是 /groups/available 里的公价倍率，算毛利必须用专属倍率。
"""
import argparse
import datetime
import hashlib
import html
import json
import os
import shutil
import sqlite3
import urllib.request

DB = "/mnt/data/relay/data/relay.db"
CREDS = "/root/.upstream-creds.json"
OUT_DIR = "/var/www/pricing"
REPO_OUT = "/mnt/data/relay-workspace/reports/pricing.html"
TOKEN = "jlp-9x3k7q"  # 公网访问路径随机串，nginx 只放行这一个文件
TZ = datetime.timezone(datetime.timedelta(hours=8))

# 我方分组 → 展示用短名（顺序即页面顺序）
ORDER = [
    "0.8折DeepSeek",
    "🚀 DeepSeek【官key】【谷峰计费】",
    "💎 ChatGPT-Plus 【稳定不降智慧】【优先选这个】",
    "💎 ChatGPT 【官key】【首选】支持最新6.2模型",
    "💎 ChatGPT-Pro【高缓存】【不降智】",
    "Claude-CCMAX 【满血版】",
    "🧠 GLM",
    "Kimi 官key",
    "⚡ Grok Ultra",
    "🖼 GPT Image",
    "🍌 Nano Banana",
]
SHORT = {
    "0.8折DeepSeek": "DeepSeek 0.8折",
    "🚀 DeepSeek【官key】【谷峰计费】": "DeepSeek 官key",
    "💎 ChatGPT-Plus 【稳定不降智慧】【优先选这个】": "GPT-Plus",
    "💎 ChatGPT 【官key】【首选】支持最新6.2模型": "GPT 官key",
    "💎 ChatGPT-Pro【高缓存】【不降智】": "GPT-Pro 高缓存",
    "Claude-CCMAX 【满血版】": "Claude-CCMAX",
    "🧠 GLM": "GLM",
    "Kimi 官key": "Kimi",
    "⚡ Grok Ultra": "Grok",
    "🖼 GPT Image": "GPT Image",
    "🍌 Nano Banana": "Nano Banana",
}
PEAK_GROUPS = {"0.8折DeepSeek", "🚀 DeepSeek【官key】【谷峰计费】"}
# 上游按张/按次计费的模型：价从 /v1/models 的 per_request_pricing 读，不要写死
# 上游按 token、我们按次卖的 tool 模型
TOOLS = {"deepseek-search", "deepseek-fetch", "deepseek-ocr", "deepseek-asr", "deepseek-tts"}

# claudex 生图：/v1/models 不带 per_request_pricing，单价来自其分组描述（¥0.02/张等，实际按 USD 计）
CLX_IMAGE = {
    "gemini-nano-banana-2": 0.02,
    "gemini-nano-banana-2.1": 0.04,
    "gemini-nano-banana-pro": 0.08,
    "gpt-image-2": 0.03,
    "gpt-image-2.5": 0.04,
    "gpt-image-2.6": 0.03,
}


def http_json(url, token=None, data=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    req = urllib.request.Request(url, data=json.dumps(data).encode() if data else None, headers=headers)
    with urllib.request.urlopen(req, timeout=90) as f:
        return json.load(f)


def bingshan():
    c = json.load(open(CREDS))["bingshan"]
    base = c["base"].rstrip("/")
    tok = http_json(base + "/api/v1/auth/login",
                    data={"username": c["email"], "email": c["email"], "password": c["password"]})["data"]["access_token"]
    keys = http_json(base + "/api/v1/keys?page_size=100", tok)["data"]["items"]
    groups = {g["id"]: g for g in http_json(base + "/api/v1/groups/available", tok)["data"]}
    rates = http_json(base + "/api/v1/groups/rates", tok)["data"]
    out = {}
    for k in keys:
        d = http_json(base + "/v1/models", k["key"])
        gid = k.get("group_id")
        pub = groups.get(gid, {}).get("rate_multiplier")
        out[k["id"]] = {
            "id": k["id"],
            "name": k.get("name"), "group_id": gid,
            "group": groups.get(gid, {}).get("name", ""),
            "public_rate": pub,
            "rate": rates.get(str(gid), pub),  # 专属倍率优先，没有就是公价
            "models": [{"id": m.get("id"), "pricing": m.get("pricing") or {},
                        "per_request": (m.get("per_request_pricing") or {}).get("per_request")}
                       for m in d["data"]],
            "key_hash": hashlib.sha256(k["key"].encode()).hexdigest()[:10],
        }
    return out, base, tok


def local():
    db = sqlite3.connect("file:%s?mode=ro" % DB, uri=True)
    models = {r[0]: {"in": r[1], "out": r[2], "cr": r[3], "per": r[4]}
              for r in db.execute("select name,input_price,output_price,cache_read_price,per_request_price from models")}
    groups = {r[0]: r[1] for r in db.execute("select name,ratio from groups")}
    chans = [{"id": r[0], "name": r[1], "group": r[2], "models": r[3], "api_key": r[4], "base_url": r[5]}
             for r in db.execute("select id,name,\"group\",models,api_key,base_url from channels where status=1")]
    return models, groups, chans


def fmt(x):
    if x is None:
        return "—"
    s = ("%.4f" % x).rstrip("0").rstrip(".")
    return s or "0"


def triple(a, b, c):
    return "%s / %s / %s" % (fmt(a), fmt(b), fmt(c))


def margin_class(m):
    if m is None:
        return "warn"
    if m >= 60:
        return "hot"
    if m >= 40:
        return "good"
    if m >= 30:
        return "mid"
    return "low"


def build():
    up, base, tok = bingshan()
    models, groups, chans = local()
    by_hash = {v["key_hash"]: v for v in up.values()}
    sections = []
    for ch in chans:
        h = hashlib.sha256((ch["api_key"] or "").encode()).hexdigest()[:10]
        u = by_hash.get(h)
        if not u:
            continue
        gname = ch["group"].split(",")[0]
        if gname not in ORDER:
            continue
        gr = groups.get(gname, 1.0)
        own = set(ch["models"].split(",")) if ch["models"] else set()
        rows = []
        for m in u["models"]:
            mid = m["id"]
            if mid not in own:
                continue
            p = m["pricing"]
            base_in, base_out, base_cr = p.get("input"), p.get("output"), p.get("cache_read")
            ours = models.get(mid, {})
            cost = [None if base_in is None else base_in * u["rate"],
                    None if base_out is None else base_out * u["rate"],
                    None if base_cr is None else base_cr * u["rate"]]
            sell = [ours.get("in", 0) * gr, ours.get("out", 0) * gr, ours.get("cr", 0) * gr]
            is_tool = mid in TOOLS
            per_req = m.get("per_request")
            is_image = per_req is not None
            if is_image:
                cost_txt = "$%s/张（上游）" % fmt(per_req * u["rate"])
                sell_txt = "$%s/张" % fmt(ours.get("per", 0))
                mgn = (1 - per_req * u["rate"] / ours["per"]) if ours.get("per") else None
            elif is_tool:
                cost_txt = triple(*cost)
                sell_txt = "$%s/次" % fmt(ours.get("per", 0))
                mgn = None
            else:
                cost_txt = triple(*cost)
                sell_txt = triple(*sell)
                mgn = (1 - cost[0] / sell[0]) if (cost[0] and sell[0]) else None
            rows.append({"id": mid, "up": "—（按张）" if is_image else triple(base_in, base_out, base_cr),
                         "cost": cost_txt, "sell": sell_txt, "mgn": mgn,
                         "note": "上游按 token 计费" if is_tool else ("上游按张计费（$%s/张）" % fmt(per_req * u["rate"]) if is_image else "")})
        extras = [m["id"] for m in u["models"]
                  if m["id"] not in own and m["id"] not in models]
        sections.append({"key_id": u["id"], "extras": extras, "group": gname, "short": SHORT[gname], "gr": gr,
                         "up_rate": u["rate"], "pub_rate": u["public_rate"],
                         "peak": gname in PEAK_GROUPS, "rows": rows})
    # claudex 渠道（生图）：bingshan 报表里没有它的 key，单独按 CCX_IMAGE 单价补进来
    for ch in chans:
        if "claudex.org" not in (ch["base_url"] or ""):
            continue
        gname = (ch["group"] or "").split(",")[0]
        if gname not in ORDER:
            continue
        gr = groups.get(gname, 1.0)
        own = [x for x in (ch["models"] or "").split(",") if x]
        if not own:
            continue
        sec = next((x for x in sections if x["group"] == gname), None)
        if sec is None:
            sec = {"key_id": 0, "extras": [], "group": gname, "short": SHORT[gname], "gr": gr,
                   "up_rate": 1.0, "pub_rate": None, "peak": gname in PEAK_GROUPS, "rows": [], "up_name": "claudex"}
            sections.append(sec)
        sec["up_name"] = sec.get("up_name") or "claudex"
        for mid in own:
            ours = models.get(mid, {})
            cost = CLX_IMAGE.get(mid)
            per = ours.get("per", 0)
            mgn = (1 - cost / per) if (cost and per) else None
            sec["rows"].append({"id": mid, "up": "—（按张）",
                                "cost": ("$%s/张（claudex）" % fmt(cost)) if cost else "待补",
                                "sell": "$%s/张" % fmt(per), "mgn": mgn,
                                "note": ("上游 claudex 按张 $%s/张" % fmt(cost)) if cost else "上游价待补"})
    # 图片分组：上游按张计费会随尺寸浮动，补一条今天实际账单均价，避免只看列表价高估毛利
    for sec in sections:
        if not any(r["up"] == "—（按张）" for r in sec["rows"]):
            continue
        try:
            today = datetime.datetime.now(TZ).date()
            st = http_json("%s/api/v1/usage/stats?start_date=%s&end_date=%s&timezone=Asia/Shanghai&api_key_id=%d"
                           % (base, today, today, sec["key_id"]), tok)["data"]
            reqs = st.get("total_requests") or 0
            nom = st.get("total_cost") or 0
            if reqs:
                sec["img_avg"] = nom / reqs
        except Exception:
            pass
    return sections


CSS = """
:root{color-scheme:dark}
*{box-sizing:border-box;margin:0;padding:0}
body{background:
radial-gradient(900px 460px at 8% -6%,rgba(56,189,248,.16),transparent 62%),
radial-gradient(760px 420px at 96% 2%,rgba(167,139,250,.14),transparent 60%),
radial-gradient(680px 420px at 50% 100%,rgba(94,234,212,.07),transparent 65%),#05070d;
color:#e2e8f0;min-height:100vh;padding:34px 14px 70px;
font-family:"PingFang SC","Microsoft YaHei",system-ui,-apple-system,sans-serif;
-webkit-font-smoothing:antialiased}
.wrap{width:100%;max-width:780px;margin:0 auto}
.brand{display:flex;align-items:center;gap:9px;font-size:10.5px;letter-spacing:.34em;color:rgba(226,232,240,.5)}
.dot{width:7px;height:7px;border-radius:50%;background:#5eead4;box-shadow:0 0 12px #5eead4}
h1{margin:20px 0 8px;font-size:clamp(28px,8.4vw,42px);font-weight:900;letter-spacing:-.04em;
background:linear-gradient(96deg,#fff,#9fd8ff 52%,#c4b5fd);-webkit-background-clip:text;background-clip:text;color:transparent}
.sub{color:rgba(226,232,240,.48);font-size:12px;letter-spacing:.1em}
.meta{margin-top:14px;display:flex;flex-wrap:wrap;gap:6px}
.tag{font-size:10.5px;letter-spacing:.06em;color:rgba(226,232,240,.66);border:1px solid rgba(255,255,255,.12);
background:rgba(255,255,255,.04);border-radius:999px;padding:4px 9px}
.chips{display:flex;gap:7px;overflow-x:auto;padding:18px 2px 6px;scrollbar-width:none}
.chips::-webkit-scrollbar{display:none}
.chip{flex:0 0 auto;text-decoration:none;color:#cbd5e1;font-size:11.5px;letter-spacing:.04em;
border:1px solid rgba(255,255,255,.12);background:rgba(255,255,255,.04);border-radius:999px;padding:7px 12px}
.chip:active{border-color:rgba(94,234,212,.6);color:#5eead4}
.sum{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px;margin-top:12px}
@media(min-width:640px){.sum{grid-template-columns:repeat(3,minmax(0,1fr))}}
.scard{border:1px solid rgba(255,255,255,.09);border-radius:14px;padding:11px 12px;background:rgba(255,255,255,.035);
display:flex;justify-content:space-between;align-items:center;gap:8px;text-decoration:none;color:inherit}
.scard:active{transform:scale(.985)}
.scard .n{font-size:12px;color:rgba(226,232,240,.72)}
.scard .m{font-size:16px;font-weight:800;letter-spacing:-.02em}
h2{margin:34px 0 10px;font-size:11px;letter-spacing:.3em;color:rgba(148,163,184,.62);font-weight:700}
.gcard{margin-top:12px;border:1px solid rgba(255,255,255,.1);border-radius:18px;overflow:hidden;
background:linear-gradient(180deg,rgba(255,255,255,.055),rgba(255,255,255,.018))}
.ghead{padding:15px 15px 13px;border-bottom:1px solid rgba(255,255,255,.07);
display:flex;flex-wrap:wrap;align-items:center;gap:7px}
.gname{font-size:15.5px;font-weight:800;letter-spacing:-.01em;margin-right:auto}
.badge{font-size:10px;letter-spacing:.04em;border-radius:6px;padding:3px 7px;border:1px solid rgba(255,255,255,.12);
color:rgba(226,232,240,.6);background:rgba(255,255,255,.03)}
.badge b{color:#5eead4;font-weight:700}
.row{padding:11px 15px;border-bottom:1px solid rgba(255,255,255,.05)}
.row:last-child{border-bottom:0}
.rtop{display:flex;align-items:center;gap:8px;margin-bottom:7px}
.mname{font-size:13px;font-weight:650;letter-spacing:.01em}
.pill{margin-left:auto;font-size:11px;font-weight:800;border-radius:999px;padding:3px 9px;letter-spacing:.01em}
.pill.hot{color:#0b2f2a;background:linear-gradient(92deg,#5eead4,#7dd3fc)}
.pill.good{color:#052e2b;background:linear-gradient(92deg,#67e8f9,#93c5fd)}
.pill.mid{color:#2a2105;background:linear-gradient(92deg,#fcd34d,#fbbf24)}
.pill.low{color:#2a1205;background:linear-gradient(92deg,#fdba74,#fb923c)}
.pill.warn{color:rgba(226,232,240,.7);background:rgba(255,255,255,.08);border:1px dashed rgba(255,255,255,.22)}
.rgrid{display:grid;grid-template-columns:1.1fr 1.15fr 1.15fr;gap:6px}
.cell{min-width:0}
.k{display:block;font-size:9.5px;letter-spacing:.14em;color:rgba(148,163,184,.55);margin-bottom:2px}
.v{display:block;font-size:11.5px;color:rgba(226,232,240,.86);font-variant-numeric:tabular-nums;
white-space:nowrap;overflow:hidden;text-overflow:ellipsis;font-family:ui-monospace,SFMono-Regular,Menlo,monospace}
.v.sell{color:#a7f3d0}
.note{margin-top:5px;font-size:10px;color:#fbbf24cc;letter-spacing:.03em}
.lead{margin-top:16px;border:1px solid rgba(94,234,212,.22);border-radius:16px;padding:14px 15px;
background:linear-gradient(180deg,rgba(94,234,212,.07),rgba(94,234,212,.02))}
.lead h3{font-size:11px;letter-spacing:.24em;color:#5eead4;margin-bottom:9px}
.lead li{list-style:none;font-size:12px;line-height:1.65;color:rgba(226,232,240,.8);padding-left:14px;position:relative}
.lead li:before{content:"";position:absolute;left:0;top:8px;width:5px;height:5px;border-radius:50%;background:rgba(94,234,212,.75)}
.foot{margin-top:30px;font-size:10px;color:rgba(148,163,184,.42);letter-spacing:.08em;line-height:1.8}
"""


def render(sections, now):
    total_models = sum(len(s["rows"]) for s in sections)
    sum_cards = []
    for s in sections:
        ms = [r["mgn"] for r in s["rows"] if r["mgn"] is not None]
        m = sum(ms) / len(ms) if ms else None
        cls = margin_class(m)
        sum_cards.append(
            '<a class="scard" href="#g-%s"><span class="n">%s</span><span class="m pill %s" style="margin:0">%s</span></a>'
            % (html.escape(s["short"]), html.escape(s["short"]), cls, "—" if m is None else "%.1f%%" % (m * 100)))
    chips = "".join('<a class="chip" href="#g-%s">%s</a>' % (html.escape(s["short"]), html.escape(s["short"])) for s in sections)
    parts = []
    for s in sections:
        head = ('<div class="ghead"><span class="gname">%s</span>'
                '<span class="badge">我方倍率 <b>%s</b></span>'
                '<span class="badge">上游专属 <b>%s</b></span>'
                '<span class="badge">公价 %s</span>%s</div>'
                % (html.escape(SHORT[s["group"]]), fmt(s["gr"]), fmt(s["up_rate"]), fmt(s["pub_rate"]),
                   '<span class="badge">谷峰计费</span>' if s["peak"] else ""))
        rows = []
        for r in s["rows"]:
            if r["up"] == "—（按张）" and s.get("img_avg") and "claudex" not in r["note"]:
                r["note"] = (r["note"] + "；今日实际均 $%s/张" % fmt(s["img_avg"])).strip("；")
            pill = ('<span class="pill %s">%s</span>' % (margin_class(r["mgn"]),
                    "—" if r["mgn"] is None else "毛利 %.1f%%" % (r["mgn"] * 100)))
            note = '<div class="note">%s</div>' % html.escape(r["note"]) if r["note"] else ""
            rows.append(
                '<div class="row"><div class="rtop"><span class="mname">%s</span>%s</div>'
                '<div class="rgrid">'
                '<div class="cell"><span class="k">上游列表</span><span class="v">%s</span></div>'
                '<div class="cell"><span class="k">我方成本</span><span class="v">%s</span></div>'
                '<div class="cell"><span class="k">现售价</span><span class="v sell">%s</span></div>'
                '</div>%s</div>'
                % (html.escape(r["id"]), pill, html.escape(r["up"]), html.escape(r["cost"]), html.escape(r["sell"]), note))
        parts.append('<div id="g-%s">%s<div class="gcard">%s%s</div></div>'
                     % (html.escape(s["short"]), '<div style="height:22px"></div>', head, "".join(rows)))

    ex = [(s["short"], s["extras"]) for s in sections if s.get("extras")]
    extra_html = ""
    if ex:
        li = "".join('<li><b>%s</b>：%s</li>' % (html.escape(n), html.escape("、".join(x)))
                     for n, x in ex)
        extra_html = ('<h2>上游有、我们还没上架</h2><div class="lead" style="border-color:rgba(167,139,250,.26);'
                      'background:linear-gradient(180deg,rgba(167,139,250,.07),rgba(167,139,250,.02))">'
                      '<h3 style="color:#c4b5fd">待定价 / 待上架</h3><ul>' + li + '</ul></div>')
    return """<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta name="theme-color" content="#05070d">
<title>啾灵 · 上游成本与毛利率</title><style>%s</style></head><body><div class="wrap">
<div class="brand"><span class="dot"></span>啾灵 · 中转站</div>
<h1>上游成本 &amp; 毛利率</h1>
<p class="sub">UPSTREAM COST · PRICING · MARGIN</p>
<div class="meta"><span class="tag">%s</span><span class="tag">%d 个分组 · %d 个模型</span>
<span class="tag">倍率 = bingshan 专属倍率</span><span class="tag">单位 $/1M tokens（入/出/缓存）</span></div>
<div class="sum">%s</div>
<div class="chips">%s</div>
<div class="lead"><h3>看之前先知道</h3><ul>
<li>上游成本 = 上游列表价 × <b>你的专属倍率</b>；现售价 = 我们的模型价 × 我方分组倍率；毛利 = 1 − 成本/售价。</li>
<li>DeepSeek 官key / 0.8 折是<b>谷峰计费</b>：峰时（工作日 9-12、14-18）双方都 ×2，毛利率不变。</li>
<li>表中 tool 模型上游按 token 计费、我们按次收 $0.01，口径没统一，毛利先留空。</li>
</ul></div>
<h2>逐分组明细</h2>
%s
%s
<div class="foot">生成时间 %s（Asia/Shanghai）· 数据源：bingshan 实时接口 + 本机生产库<br>
上游列表价来自 /v1/models，专属倍率来自 /api/v1/groups/rates，售价来自 models × groups.ratio</div>
</div></body></html>""" % (CSS, now.strftime("%Y-%m-%d %H:%M"), len(sections), total_models,
                         "".join(sum_cards), chips, "".join(parts), extra_html, now.strftime("%Y-%m-%d %H:%M"))


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--no-publish", action="store_true")
    args = ap.parse_args()
    sections = build()
    now = datetime.datetime.now(TZ)
    page = render(sections, now)
    os.makedirs(os.path.dirname(REPO_OUT), exist_ok=True)
    open(REPO_OUT, "w").write(page)
    if args.no_publish:
        print("已生成：%s（未发布）" % REPO_OUT)
        return
    os.makedirs(OUT_DIR, exist_ok=True)
    dst = os.path.join(OUT_DIR, TOKEN + ".html")
    open(dst, "w").write(page)
    os.chmod(dst, 0o644)
    ip = os.popen("hostname -I | awk '{print $1}'").read().strip()
    print("已生成：%s（%d 字节）" % (dst, len(page)))
    print("访问：http://%s:8088/%s.html" % (ip, TOKEN))


if __name__ == "__main__":
    main()
