#!/usr/bin/env python3
"""今日毛利报表（收入来自 logs，成本来自上游真实账单）。

用法：
  python3 ops/profit-report.py                 # 按分组（默认，口径要求：不同分组渠道/倍率不同，不要跨组合并）
  python3 ops/profit-report.py --by model      # 按模型
  python3 ops/profit-report.py --by channel    # 按渠道（看哪个渠道在亏）
  python3 ops/profit-report.py --date 2026-11-24 --json

口径：
  * 收入 = logs.cost 之和，剔除 user_id=1（站长自用）；
  * 成本 = 上游按 key 的实际扣费，站长自用部分按 base cost 占比剔除；
  * 多渠共享同一把上游 key 时，成本只算一次，按 base cost 权重分摊；
  * 一个上游模型被映射成多个我方模型名时，同 key 的成本按权重分摊；
  * 表格是「净口径」（两侧都剔站长自用），末尾附「对账」把上游毛成本
    （= 上游控制台今天看到的实际扣费）和净成本拆开；
  * sub2api（niucodes/claudecodes）限制并发登录数，token 会缓存复用，
    取数失败会告警并以退出码 1 结束，避免成本被静默算成 0。
"""
import argparse, json, os, re, sqlite3, sys, time
from collections import defaultdict
from datetime import datetime, date
from urllib import request
from urllib.error import HTTPError
from zoneinfo import ZoneInfo

CREDS = "/root/.upstream-creds.json"
OLD_BINGSHAN_CREDS = "/root/.upstream-creds-old-bingshan.json"
CLAUDEX_WEB_SESSION = "/mnt/data/relay/state/claudex_web.json"
TOKEN_CACHE = "/root/.cache/relay-profit/sub2api-token.json"
EXT_TOKEN_CACHE = "/root/.cache/relay-profit/ext-token.json"
TZ = ZoneInfo("Asia/Shanghai")
UA = {"User-Agent": "relay-profit/1.0"}
PROVIDERS = ("bingshan_vip", "bingshan", "claudex", "zhenghui", "niucodes", "claudecodes")
# niucodes 与 claudecodes 是同一个 sub2api 账号（id 3124），账单只算一份
ACCOUNT_OF = {"niucodes": "sub2api", "claudecodes": "sub2api"}


def http_json(url, headers=None, timeout=30, retries=4):
    """带重试的 GET：上游（bingshan）偶发握手超时/连接被掐，重试几次基本都能拿全。"""
    h = dict(UA)
    if headers:
        h.update(headers)
    last = None
    for attempt in range(retries + 1):
        try:
            with request.urlopen(request.Request(url, headers=h), timeout=timeout) as r:
                return json.loads(r.read().decode() or "{}")
        except Exception as e:  # 超时、SSL 握手失败、连接被重置都重试
            last = e
            if attempt < retries:
                time.sleep(1.5 * (attempt + 1))
    raise last


def ext_base(base):
    """旧 bingshan 主站提供了 /ext/jiuling/v1 只读接口（不受 Cloudflare Turnstile 影响）。
    2026-12-15 新开的 BS VIP（nb.vip.bingshan.xyz）没有 ext 接口，走 /api/v1/*。"""
    if "bingshan" in base and "nb.vip" not in base:
        return base.rstrip("/") + "/ext/jiuling/v1"
    return ""


def _ext_token(base, username, password):
    # 复用缓存 token（JWT exp 前 60 秒内有效），避免每次运行都密码登录触发限频
    try:
        import base64 as _b64
        d = json.load(open(EXT_TOKEN_CACHE))
        tok = d.get(base)
        if tok:
            seg = tok.split(".")[1]
            exp = json.loads(_b64.urlsafe_b64decode(seg + "=" * (-len(seg) % 4))).get("exp", 0)
            if exp - 60 > time.time():
                return tok
    except Exception:
        pass
    body = {"username": username, "password": password}
    if "@" in (username or ""):
        body["email"] = username
    req = request.Request(ext_base(base) + "/auth/token",
                          data=json.dumps(body).encode(),
                          headers={**UA, "Content-Type": "application/json"}, method="POST")
    with request.urlopen(req, timeout=25) as r:
        d = json.loads(r.read().decode())
    tok = (d.get("data") or {}).get("access_token")
    if not tok:
        raise RuntimeError(f"ext 登录失败: {d.get('message') or d}")
    try:
        import os as _os
        _os.makedirs(_os.path.dirname(EXT_TOKEN_CACHE), exist_ok=True)
        try:
            cache = json.load(open(EXT_TOKEN_CACHE))
        except Exception:
            cache = {}
        cache[base] = tok
        with open(EXT_TOKEN_CACHE, "w") as f:
            json.dump(cache, f)
        _os.chmod(EXT_TOKEN_CACHE, 0o600)
    except Exception:
        pass
    return tok


def _claudex_web_token(base):
    if "claudex" not in (base or ""):
        return None
    try:
        with open(CLAUDEX_WEB_SESSION) as f:
            d = json.load(f)
        return d.get("auth_token") or None
    except Exception:
        return None


def newapi_token(base, username, password):
    if ext_base(base):
        try:
            return _ext_token(base, username, password)
        except Exception:
            pass
    claudex_tok = _claudex_web_token(base)
    if claudex_tok:
        return claudex_tok
    body = {"username": username, "password": password}
    if "@" in (username or ""):
        body["email"] = username
    req = request.Request(base + "/api/v1/auth/login",
                          data=json.dumps(body).encode(),
                          headers={**UA, "Content-Type": "application/json"}, method="POST")
    with request.urlopen(req, timeout=25) as r:
        d = json.loads(r.read().decode())
    tok = (d.get("data") or {}).get("access_token")
    if not tok:
        raise RuntimeError(f"登录失败 {base}: {d.get('message') or d}")
    return tok


def newapi_keys(base, token):
    root = ext_base(base) or base
    path = "/keys?page_size=100" if ext_base(base) else "/api/v1/keys?page_size=100"
    d = http_json(root + path, headers={"Authorization": f"Bearer {token}"})
    return (d.get("data") or {}).get("items", [])


def newapi_cost(base, token, key_id, day):
    if ext_base(base):
        q = (f"{ext_base(base)}/usage/stats?start_date={day}&end_date={day}"
             f"&timezone=Asia/Shanghai&api_key_id={key_id}")
    else:
        q = (f"{base}/api/v1/usage/stats?start_date={day}&end_date={day}"
             f"&timezone=Asia/Shanghai&api_key_id={key_id}")
    d = http_json(q, headers={"Authorization": f"Bearer {token}"})
    return float((d.get("data") or {}).get("total_actual_cost") or 0)


def _sub2api_stat(base, tok, start_ts):
    d = http_json(f"{base}/api/log/self/stat?type=2&start_timestamp={start_ts}",
                  headers={"Authorization": f"Bearer {tok}"})
    data = d.get("data") or {}
    if "quota" not in data:
        raise RuntimeError(f"{base} 用量接口返回缺少 quota 字段")
    return float(data["quota"] or 0) / 500000.0


def _load_token_cache():
    try:
        with open(TOKEN_CACHE) as f:
            return json.load(f)
    except Exception:
        return {}


def _save_token_cache(cache):
    os.makedirs(os.path.dirname(TOKEN_CACHE), exist_ok=True)
    fd = os.open(TOKEN_CACHE, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w") as f:
        json.dump(cache, f)


def sub2api_account_cost(base, username, password, start_ts):
    """sub2api 的分页接口会重复返回第一页，按账号统计取当日总额更可靠。
    返回 USD（quota / 500000）。

    注意：该账号限制并发登录（409 AUTH_SESSION_LIMIT），登录后不退会一直占
    名额；报表连跑几次后所有登录都会被拒，成本就会被静默算成 0。所以这里
    缓存并复用 token，只有拿到 401 才重新登录。
    """
    cache = _load_token_cache()
    tok = cache.get(base)
    if tok:
        try:
            return _sub2api_stat(base, tok, start_ts)
        except HTTPError as e:
            if e.code != 401:
                raise
            cache.pop(base, None)
    body = json.dumps({"username": username, "password": password}).encode()
    req = request.Request(base + "/api/user/login", data=body,
                          headers={**UA, "Content-Type": "application/json"}, method="POST")
    try:
        with request.urlopen(req, timeout=25) as r:
            tok = (json.loads(r.read().decode()).get("data") or {}).get("access_token")
    except HTTPError as e:
        if e.code == 409:
            raise RuntimeError(
                "登录被拒(409 AUTH_SESSION_LIMIT)：账号并发会话已满。"
                "去 niucodes 面板退出多余登录，或等旧会话过期后重跑") from e
        raise
    if not tok:
        raise RuntimeError("登录失败：返回里没有 access_token")
    cache[base] = tok
    _save_token_cache(cache)
    return _sub2api_stat(base, tok, start_ts)


def provider_of(base_url):
    # BS VIP 域名也含 bingshan，必须先按域名识别成独立 provider
    if "nb.vip.bingshan" in base_url:
        return "bingshan_vip"
    for p in PROVIDERS:
        if p in base_url:
            return p
    return None


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--db", default="/mnt/data/relay/data/relay.db")
    ap.add_argument("--date", default=date.today().isoformat())
    ap.add_argument("--by", choices=("model", "channel", "group"), default="group")
    ap.add_argument("--json", action="store_true")
    args = ap.parse_args()

    d0 = datetime.fromisoformat(args.date).replace(tzinfo=TZ)
    start = int(d0.timestamp())
    day = args.date

    con = sqlite3.connect(f"file:{args.db}?mode=ro", uri=True)
    con.row_factory = sqlite3.Row
    chans = {r["id"]: dict(r) for r in con.execute(
        "select id,name,base_url,api_key,model_mapping,status,\"group\" g from channels")}
    # 上游 /api/v1/keys 已不再返回明文 key（2026-11-30 起为空串），
    # 改用渠道名里的「(组N)」对上游 key 的 group_id 兜底。
    api_group = {}
    for c in chans.values():
        m = re.search(r"\(组(\d+)\)", c["name"] or "")
        if m:
            api_group[c["api_key"]] = int(m.group(1))
    prices = {r["model"]: dict(r) for r in con.execute(
        "select name model,input_price,output_price,cache_read_price,cache_write_price from models")}
    logs = [dict(r) for r in con.execute("""
        select channel_id, channel_name, "group", model, user_id, count(*) n, sum(cost) cost,
               sum(prompt_tokens) p, sum(completion_tokens) c,
               sum(cache_read_tokens) cr, sum(cache_write_tokens) cw
        from logs where created_at>=? and created_at<?+86400 group by 1,2,3,4,5""",
        (start, start)).fetchall()]

    # —— 历史渠道归集 ——
    # 渠道删掉后日志还在，但 channels 表里没有它的 base_url/api_key，成本按 key 归集时
    # 会漏掉（表现为「已删渠道 100% 毛利、同 key 的活跃渠道白扛成本」）。
    # 这里做两步：
    #   1) niu 系（niucodes/claudecodes）渠道已全部下线，按口径「不用管」整行剔除；
    #   2) 其它已删/停用渠道，若其分组下只有一个活跃渠道且同上游，视为共用那把 key，
    #      把用量并入该渠道的账单分摊（并在输出里保留原渠道名）。
    active = {cid: c for cid, c in chans.items() if c["status"] == 1}
    name_of = {}
    for r in logs:
        name_of.setdefault(r["channel_id"], r["channel_name"] or str(r["channel_id"]))
    PROVIDER_BY_PREFIX = (("Bingshan", "bingshan"), ("Claudex", "claudex"),
                          ("Zhenghui", "zhenghui"),
                          ("Niucodes", "niucodes"), ("Claudecodes", "claudecodes"))

    def provider_from_name(n):
        for pfx, prov in PROVIDER_BY_PREFIX:
            if (n or "").startswith(pfx):
                return prov
        return None

    hist_notes = []
    fallback, dropped, kept = {}, [], []
    for r in logs:
        cid = r["channel_id"]
        c = chans.get(cid)
        # 渠道仍在表里（即使已停用）就保留原始归属：当天中途切过渠道时，
        # 停用渠道前半天用量也必须取它自己那把 key 的成本，不能只认 active。
        if c is not None:
            kept.append(r)
            continue
        prov = provider_from_name(r["channel_name"])
        if prov in ("niucodes", "claudecodes"):
            dropped.append(r)          # niu 已下线，不计
            continue
        cand = [x for x in active.values()
                if prov and provider_of(x["base_url"] or "") == prov
                and r["group"] and r["group"] in (x["g"] or "").split(",")]
        if len(cand) == 1:
            fallback[cid] = cand[0]["id"]
            kept.append(r)
        else:
            kept.append(r)              # 无法可靠归集：保留收入，成本会偏低，末尾告警
            dropped.append(None)
    logs = kept
    if dropped:
        n_niu = sum(1 for x in dropped if x)
        unattr = sum(1 for x in dropped if x is None)
        if n_niu:
            hist_notes.append(f"已剔除 niu 系（niucodes/claudecodes）历史渠道用量 {n_niu} 组")
        if unattr:
            unattr_rev = sum((x["cost"] or 0) / 1e6 for x in logs
                             if x["channel_id"] not in chans
                             and x["channel_id"] not in fallback) if unattr else 0.0
            hist_notes.append(
                f"{unattr} 组历史渠道用量无法归集成本（同分组活跃渠道不唯一），涉及收入 ${unattr_rev:.2f}")

    def base_usd(r):
        # 注意：prompt_tokens 里已经包含 cache_read_tokens（与 internal/billing 的计费口径一致），
        # 未命中的输入要扣掉缓存部分再按输入价计，否则缓存会被重复计一次、权重失真。
        pr = prices.get(r["model"]) or {}
        uncached = max(0, (r["p"] or 0) - (r["cr"] or 0))
        u = (uncached * (pr.get("input_price") or 0)
             + (r["c"] or 0) * (pr.get("output_price") or 0)
             + (r["cr"] or 0) * (pr.get("cache_read_price") or 0)
             + (r["cw"] or 0) * (pr.get("cache_write_price") or 0)) / 1e6
        return u if u > 0 else (r["cost"] or 0) / 1e6

    # 收入与 base 权重（rev 是净收入，gross_rev 含站长自用）
    rev, reqs, base_w, self_base_w = defaultdict(float), defaultdict(int), defaultdict(float), defaultdict(float)
    gross_rev = boss_rev = 0.0
    for r in logs:
        cid, model, grp_name = r["channel_id"], r["model"], (r["group"] or "")
        grp = cid if args.by == "channel" else (grp_name if args.by == "group" else model)
        w = base_usd(r)
        base_w[(cid, model, grp_name)] += w
        gross_rev += (r["cost"] or 0) / 1e6
        if r["user_id"] == 1:
            boss_rev += (r["cost"] or 0) / 1e6
            self_base_w[(cid, model, grp_name)] += w
        else:
            rev[grp] += (r["cost"] or 0) / 1e6
            reqs[grp] += r["n"]

    creds = json.load(open(CREDS))
    # 旧 bingshan 主站凭据单独归档（登录有 Turnstile）；GPT 流量回旧站后
    # 它的成本走 /ext/jiuling/v1，必须补进 creds 才能取到当日账单。
    if "bingshan" not in creds:
        try:
            old = json.load(open(OLD_BINGSHAN_CREDS))
            if isinstance(old.get("bingshan"), dict):
                creds["bingshan"] = old["bingshan"]
        except FileNotFoundError:
            pass
    errs, prov_cache, cost_cache = [], {}, {}

    # 按 (provider, key, upstream_model) 归集
    buckets = defaultdict(list)
    for c in chans.values():
        prov = provider_of(c["base_url"] or "")
        if not prov:
            continue
        mapping = json.loads(c["model_mapping"] or "{}")
        for r in logs:
            if r["channel_id"] != c["id"] and fallback.get(r["channel_id"]) != c["id"]:
                continue
            w = base_usd(r)
            if w <= 0:
                continue
            buckets[(prov, c["api_key"], mapping.get(r["model"], r["model"]))].append(
                (r["channel_id"], r["model"], r["group"] or "", w))

    for (prov, api_key, up_model), items in buckets.items():
        ck = (prov, api_key) if prov in ("bingshan", "bingshan_vip", "claudex", "zhenghui") else (prov, api_key, up_model)
        if ck in cost_cache:
            continue
        cfg = creds.get(prov) or {}
        base = (cfg.get("base") or "").rstrip("/")
        try:
            if prov in ("bingshan", "bingshan_vip", "claudex", "zhenghui"):
                if prov not in prov_cache:
                    tok = newapi_token(base, cfg.get("username") or cfg.get("email"), cfg.get("password"))
                    items = newapi_keys(base, tok)
                    keys = {k.get("key"): k.get("id") for k in items if k.get("key")}
                    prefixes = {k.get("key_prefix"): k.get("id") for k in items if k.get("key_prefix")}
                    by_group = {k.get("group_id"): k.get("id") for k in items}
                    prov_cache[prov] = (tok, keys, by_group, prefixes, items)
                tok, keys, by_group, prefixes, items = prov_cache[prov]
                # zhenghui / BS VIP 的 key 列表不返回明文，按 key_prefix（渠道 key 前 8 位）对；
                # 同组可能有多把 key（含测试 key），不能只按 group_id 兜底。
                kid = keys.get(api_key)
                if not kid and prov in ("zhenghui", "bingshan_vip"):
                    kid = prefixes.get(api_key[:8])
                if not kid:
                    kid = by_group.get(api_group.get(api_key))
                if not kid:
                    first = (items[0].get("name") or items[0].get("id")) if items else "?"
                    errs.append(f"{prov} 渠道 {items[0].get('id') if items else '?'}（{first}）的 key 未匹配（{api_key[:8]}…）")
                    cost_cache[ck] = 0.0
                    continue
                cost_cache[ck] = newapi_cost(base, tok, kid, day)
            else:
                ck2 = (ACCOUNT_OF.get(prov, prov), "account")
                if ck2 not in cost_cache:
                    cost_cache[ck2] = sub2api_account_cost(base, cfg.get("username"), cfg.get("password"), start)
                cost_cache[ck] = 0.0  # 占位，避免重复拉取
        except Exception as e:
            errs.append(f"{prov} 查询失败: {e}")
            cost_cache[ck] = 0.0

    # 上游毛成本（未剔自用），后面和对账用
    gross_by_prov = defaultdict(float)
    for k, v in cost_cache.items():
        if len(k) == 2:
            gross_by_prov[k[0]] += v

    # 分摊到 (channel, model)，剔除自用
    def share_of(cid, model, grp_name):
        b = base_w[(cid, model, grp_name)]
        return 1 - (self_base_w[(cid, model, grp_name)] / b) if b > 0 else 1.0

    alloc = defaultdict(float)
    # new-api：账单是 key 级（不支持按模型过滤），按 base 权重分摊到该 key 下全部渠道/模型
    key_level = defaultdict(list)
    sub_level = defaultdict(list)   # sub2api：账号级账单，按 provider 汇总
    for (prov, api_key, up_model), items in buckets.items():
        if prov in ("bingshan", "bingshan_vip", "claudex", "zhenghui"):
            key_level[(prov, api_key)].extend(items)
        else:
            sub_level[ACCOUNT_OF.get(prov, prov)].extend(items)

    self_cost_by_prov = defaultdict(float)

    for acct, items in sub_level.items():
        cost = cost_cache.get((acct, "account"), 0.0)
        tw = sum(w for _, _, _, w in items) or 1.0
        for cid, model, grp_name, w in items:
            sh = share_of(cid, model, grp_name)
            alloc[(cid, model, grp_name)] += cost * w / tw * sh
            self_cost_by_prov[acct] += cost * w / tw * (1 - sh)

    for (prov, api_key), items in key_level.items():
        cost = cost_cache.get((prov, api_key), 0.0)
        tw = sum(w for _, _, _, w in items) or 1.0
        for cid, model, grp_name, w in items:
            sh = share_of(cid, model, grp_name)
            alloc[(cid, model, grp_name)] += cost * w / tw * sh
            self_cost_by_prov[prov] += cost * w / tw * (1 - sh)

    cost_out, base_out = defaultdict(float), defaultdict(float)
    for (cid, model, grp_name), cost in alloc.items():
        grp = cid if args.by == "channel" else (grp_name if args.by == "group" else model)
        cost_out[grp] += cost
        base_out[grp] += base_w[(cid, model, grp_name)] - self_base_w[(cid, model, grp_name)]

    rows = []
    for grp in sorted(set(rev) | set(cost_out)):
        r, c = rev.get(grp, 0.0), cost_out.get(grp, 0.0)
        if r <= 0 and c <= 0:
            continue
        rows.append({"key": grp,
                     "name": ((chans.get(grp, {}).get("name") if args.by == "channel" else grp)
                              or (name_of.get(grp) if args.by == "channel" else None) or str(grp)),
                     "requests": reqs.get(grp, 0), "revenue": r, "cost": c,
                     "profit": r - c, "margin": (r - c) / r if r else 0})

    if args.json:
        print(json.dumps({"date": day, "by": args.by, "rows": rows, "errors": errs, "notes": hist_notes,
                          "gross_revenue": round(gross_rev, 6),
                          "boss_revenue": round(boss_rev, 6),
                          "gross_cost_by_provider": {k: round(v, 6) for k, v in gross_by_prov.items()},
                          "self_cost": round(sum(self_cost_by_prov.values()), 6)},
                         ensure_ascii=False, indent=2))
        if errs:
            sys.exit(1)
        return

    tr, tc = sum(x["revenue"] for x in rows), sum(x["cost"] for x in rows)
    label = {"model": "模型", "channel": "渠道", "group": "分组"}[args.by]
    print(f"== {day} 按{label}毛利（收入剔除站长自用，成本同步剔除；成本来自上游账单）")
    print(f"{label:<28}{'请求':>7}{'收入$':>10}{'成本$':>10}{'毛利$':>10}{'毛利率':>9}")
    print("-" * 76)
    for x in rows:
        print(f"{x['name'][:26]:<28}{x['requests']:>7}{x['revenue']:>10.2f}"
              f"{x['cost']:>10.2f}{x['profit']:>10.2f}{x['margin']*100:>8.1f}%")
    print("-" * 76)
    print(f"{'合计':<28}{sum(x['requests'] for x in rows):>7}{tr:>10.2f}{tc:>10.2f}"
          f"{tr-tc:>10.2f}{(1-tc/tr)*100 if tr else 0:>8.1f}%")
    gross_cost = sum(gross_by_prov.values())
    self_cost = sum(self_cost_by_prov.values())
    prov_names = {"bingshan": "bingshan", "bingshan_vip": "bingshan_vip", "claudex": "claudex", "zhenghui": "zhenghui", "sub2api": "niucodes+claudecodes"}
    parts = "  ".join(f"{prov_names.get(k, k)} ${v:.2f}"
                      for k, v in sorted(gross_by_prov.items()) if v > 0)
    print(f"\n对账：上游毛成本 ${gross_cost:.2f}（{parts or '无'}）")
    print(f"      其中站长自用 ${self_cost:.2f}（收入侧同步剔除 ${boss_rev:.2f}；毛收入 ${gross_rev:.2f}）")
    print(f"      业务净成本 ${tc:.2f} = 毛成本 ${gross_cost:.2f} - 自用 ${self_cost:.2f}")
    for n in hist_notes:
        print("  注：" + n)
    if errs:
        print("\n警告（成本不完整，上表毛利偏高，请修好取数后重跑）：")
        for e in errs:
            print("  " + e)
        sys.exit(1)


if __name__ == "__main__":
    main()
