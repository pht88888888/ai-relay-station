#!/usr/bin/env python3
"""
把 new-api（one-api.db）迁移到自研 relay（relay.db）。

用法：
    python3 migrate-from-newapi.py --src /opt/new-api/one-api.db \
        --dst /opt/relay/data/relay.db [--dry-run]

换算口径：
    new-api quota/500000 = USD         →  relay µ$ = quota × 2
    模型 ModelRatio = 输入价($/M) ÷ 2   →  输入价 = ratio × 2
    输出价 = 输入价 × CompletionRatio
    缓存读 = 输入价 × CacheRatio
    缓存写 = 输入价（new-api 无独立比例）
    ModelPrice = 每次 USD              →  per_request_price

`billing_expr` 的两种形态都会解析：
    len <= 272000 ? tier("a", p*5 + cr*0.5 + c*30) : tier("b", ...)   → 长度分档
    weekday(...) ? tier("peak", ...) : tier("offpeak", ...)           → 峰谷时段
"""
import argparse
import json
import re
import sqlite3
import sys
import time

# ---------- 表达式解析 ----------

COEF_KEYS = ["cc12h", "cc", "cr", "c", "p"]  # 长的先匹配，避免 cc 吃掉 cc12h


def parse_tier_body(body: str) -> dict:
    """把 `p * 9 + cr * 0.3 + c * 27` 或 `fixed(0.02986)` 解析成系数。"""
    body = body.strip()
    m = re.search(r"fixed\(\s*([0-9.]+)\s*\)", body)
    if m:
        return {"per_request": float(m.group(1))}

    out = {"input": 0.0, "output": 0.0, "cache_read": 0.0, "cache_write": 0.0}
    mapping = {"p": "input", "c": "output", "cr": "cache_read", "cc": "cache_write", "cc12h": "cache_write"}
    for key in COEF_KEYS:
        pat = re.compile(r"(?<![a-zA-Z0-9_])" + key + r"\s*\*\s*([0-9]+(?:\.[0-9]+)?)")
        mm = pat.search(body)
        if mm:
            # cc12h 与 cc 同时出现时取较大的那个（12h 缓存写通常不更便宜）
            val = float(mm.group(1))
            field = mapping[key]
            if out[field] == 0 or val > out[field]:
                out[field] = val
    return out


def split_tier_calls(expr: str):
    """按出现顺序提取所有 tier("name", body)。"""
    res = []
    for m in re.finditer(r'tier\(\s*"([^"]+)"\s*,\s*', expr):
        name = m.group(1)
        i = m.end()
        depth = 0
        j = i
        while j < len(expr):
            ch = expr[j]
            if ch == "(":
                depth += 1
            elif ch == ")":
                if depth == 0:
                    break
                depth -= 1
            j += 1
        res.append((name, expr[i:j], m.start()))
    return res


def parse_time_window(expr: str):
    """从峰谷表达式里解析出 (weekdays, start, end)。"""
    wds = set()
    m = re.search(r'weekday\(\s*"[^"]+"\s*\)\s*>=\s*(\d+)\s*&&\s*weekday\(\s*"[^"]+"\s*\)\s*<=\s*(\d+)', expr)
    if m:
        lo, hi = int(m.group(1)), int(m.group(2))
        for d in range(lo, hi + 1):
            # new-api 的 weekday：0=周日；这里统一成 1=周一 … 7=周日
            wds.add(7 if d == 0 else d)
    else:
        for d in range(1, 8):
            wds.add(d)

    windows = []
    for m in re.finditer(
            r'hour\(\s*"[^"]+"\s*\)\s*>=\s*(\d+)\s*&&\s*hour\(\s*"[^"]+"\s*\)\s*<\s*(\d+)', expr):
        windows.append((int(m.group(1)), int(m.group(2))))
    return sorted(wds), windows


def parse_expression(expr: str) -> dict:
    """把一条 billing_expr 转成 {base:{...}, tiers:[...], time_tiers:[...]}。"""
    tiers = split_tier_calls(expr)
    if not tiers:
        return {}

    # 形态二：峰谷
    if "weekday(" in expr:
        bodies = [(n, parse_tier_body(b)) for n, b, _ in tiers]
        peaks = [x for x in bodies if "peak" in x[0].lower()]
        offs = [x for x in bodies if "off" in x[0].lower()]
        peak = peaks[0][1] if peaks else bodies[0][1]
        off = offs[0][1] if offs else (bodies[1][1] if len(bodies) > 1 else bodies[0][1])
        mult = 1.0
        for k in ("input", "output", "cache_read", "cache_write"):
            if off.get(k) and peak.get(k):
                mult = peak[k] / off[k]
                break
        wds, windows = parse_time_window(expr)
        base = {k: off.get(k, 0.0) for k in ("input", "output", "cache_read", "cache_write")}
        tt = []
        if mult and abs(mult - 1.0) > 1e-9:
            if not windows:
                windows = [(0, 24)]
            for (hs, he) in windows:
                tt.append({
                    "weekdays": wds,
                    "start": f"{hs:02d}:00",
                    "end": f"{he:02d}:00",
                    "multiplier": round(mult, 6),
                })
        return {"base": base, "tiers": [], "time_tiers": tt}

    # 形态三：按次阶梯 fixed()
    if all("per_request" in b for _, b in [(n, parse_tier_body(x)) for n, x, _ in tiers]):
        bounds = [int(x) for x in re.findall(r"len\s*<=\s*(\d+)", expr)]
        out_tiers = []
        lo = 0
        for idx, (_, body, _) in enumerate(tiers):
            coef = parse_tier_body(body)
            hi = bounds[idx] if idx < len(bounds) else 0
            out_tiers.append({"min": lo, "max": hi, "per_request": coef["per_request"]})
            lo = hi
        first = out_tiers[0]
        return {"base": {"per_request": first["per_request"]},
                "tiers": out_tiers[1:] if len(out_tiers) > 1 else [], "time_tiers": []}

    # 形态一：按长度分档
    bounds = [int(x) for x in re.findall(r"len\s*<=\s*(\d+)", expr)]
    out_tiers = []
    lo = 0
    for idx, (_, body, _) in enumerate(tiers):
        coef = parse_tier_body(body)
        hi = bounds[idx] if idx < len(bounds) else 0
        out_tiers.append({"min": lo, "max": hi, **coef})
        lo = hi
    first = out_tiers[0]
    base = {k: first.get(k, 0.0) for k in ("input", "output", "cache_read", "cache_write")}
    # 第一档 min 已含 0，热路径只按 max 判断即可
    return {"base": base, "tiers": out_tiers[1:] if len(out_tiers) > 1 else [], "time_tiers": []}


# ---------- 主流程 ----------

def load_options(src):
    d = {}
    for k, v in src.execute("select key,value from options"):
        d[k] = v
    return d


def json_opt(opts, key, default=None):
    raw = opts.get(key)
    if not raw:
        return default if default is not None else {}
    try:
        return json.loads(raw)
    except json.JSONDecodeError:
        return default if default is not None else {}


def remap_role(r):
    if r >= 100:
        return 10
    if r >= 10:
        return 10
    return 1


def remap_channel_type(t, name):
    """new-api 渠道类型 → relay 的协议族。"""
    n = (name or "").lower()
    if t == 14 or "claude" in n or "anthropic" in n:
        return "anthropic"
    if t == 24 or "gemini" in n:
        return "openai"  # 走 OpenAI 兼容端点
    return "openai"


def clean_setting(raw, drop_proxy=True):
    if not raw:
        return "{}"
    try:
        d = json.loads(raw)
    except json.JSONDecodeError:
        return "{}"
    if not isinstance(d, dict):
        return "{}"
    keep = {}
    for k in ("http2_connection_shards", "timeout_seconds", "disable_thinking_filter",
              "system_role_alias", "reasoning_effort_default"):
        if k in d:
            keep[k] = d[k]
    if not drop_proxy and "proxy" in d:
        keep["proxy"] = d["proxy"]
    return json.dumps(keep, ensure_ascii=False)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--src", default="/opt/new-api/one-api.db")
    ap.add_argument("--dst", default="/opt/relay/data/relay.db")
    ap.add_argument("--keep-proxy", action="store_true", help="保留上游代理设置（默认清掉，因为新站直连）")
    ap.add_argument("--dry-run", action="store_true")
    args = ap.parse_args()

    src = sqlite3.connect(f"file:{args.src}?mode=ro", uri=True)
    src.row_factory = sqlite3.Row
    dst = sqlite3.connect(args.dst)
    dst.row_factory = sqlite3.Row

    opts = load_options(src)
    now = int(time.time())
    report = []

    # ---------- 分组 ----------
    group_ratio = json_opt(opts, "GroupRatio")
    usable = json_opt(opts, "UserUsableGroups")
    groups = {}
    for name, ratio in group_ratio.items():
        groups[name] = {"ratio": float(ratio), "display": usable.get(name, name), "listable": 1}
    for name, desc in usable.items():
        if name not in groups:
            groups[name] = {"ratio": 1.0, "display": desc, "listable": 1}

    # 渠道/令牌引用了但没有任何倍率配置的分组：补一条 ratio=1、不对外展示，
    # 否则这些渠道的路由会直接失效。
    auto_groups = set()
    for row in src.execute(
            """select distinct trim(g) g from (
                   select "group" g from channels where coalesce("group",'') != ''
                   union all select "group" g from tokens where coalesce("group",'') != '')"""):
        if row["g"]:
            for g in row["g"].split(","):
                g = g.strip()
                if g and g not in groups:
                    auto_groups.add(g)
    for g in auto_groups:
        groups[g] = {"ratio": 1.0, "display": g, "listable": 0}

    # ---------- 用户 ----------
    users = src.execute(
        """select id,username,password,display_name,email,role,status,quota,used_quota,
                  coalesce("group",'') as grp, aff_code,created_at,last_login_at
           from users where coalesce(deleted_at,'') = ''"""
    ).fetchall()
    src_quota = sum(u["quota"] for u in users)
    src_used = sum(u["used_quota"] for u in users)

    # ---------- 令牌 ----------
    tokens = src.execute(
        """select id,user_id,key,name,status,remain_quota,used_quota,unlimited_quota,
                  coalesce("group",'') as grp,model_limits,allow_ips,expired_time,
                  coalesce(created_time,0) created_time,coalesce(accessed_time,0) accessed_time
           from tokens where coalesce(deleted_at,'') = ''"""
    ).fetchall()

    # ---------- 渠道 ----------
    channels = src.execute(
        """select id,name,type,base_url,key,models,coalesce("group",'') as grp,priority,weight,
                  status,coalesce(setting,'') setting,coalesce(model_mapping,'') model_mapping,
                  coalesce(tag,'') tag,coalesce(created_time,0) created_time
           from channels where coalesce(models,'') != ''"""
    ).fetchall()

    # ---------- 兑换码 ----------
    reds = src.execute(
        """select id,key,name,quota,status,coalesce(user_id,0) user_id,
                  coalesce(used_user_id,0) used_user_id,created_time,redeemed_time,expired_time
           from redemptions where coalesce(deleted_at,'') = ''"""
    ).fetchall()

    # ---------- 模型定价 ----------
    model_ratio = json_opt(opts, "ModelRatio")
    completion = json_opt(opts, "CompletionRatio")
    cache_ratio = json_opt(opts, "CacheRatio")
    model_price = json_opt(opts, "ModelPrice")
    expr = json_opt(opts, "billing_setting.billing_expr")
    expr_mode = json_opt(opts, "billing_setting.billing_mode")

    all_models = set(model_ratio) | set(model_price) | set(expr)
    pricing = {}
    for name in all_models:
        entry = {"name": name, "input": 0.0, "output": 0.0, "cr": 0.0, "cw": 0.0,
                 "per": 0.0, "tiers": "", "time_tiers": ""}
        if expr_mode.get(name) == "tiered_expr" and name in expr:
            parsed = parse_expression(expr[name])
            if parsed:
                b = parsed.get("base", {})
                entry["input"] = b.get("input", 0.0)
                entry["output"] = b.get("output", 0.0)
                entry["cr"] = b.get("cache_read", 0.0)
                entry["cw"] = b.get("cache_write", 0.0)
                entry["per"] = b.get("per_request", 0.0)
                if parsed.get("tiers"):
                    entry["tiers"] = json.dumps(parsed["tiers"], ensure_ascii=False)
                if parsed.get("time_tiers"):
                    entry["time_tiers"] = json.dumps(parsed["time_tiers"], ensure_ascii=False)
                entry["src"] = "expr"
                pricing[name] = entry
                continue
        if name in model_price:
            entry["per"] = float(model_price[name])
            entry["src"] = "price"
        else:
            inp = float(model_ratio.get(name, 0)) * 2.0
            entry["input"] = inp
            entry["output"] = inp * float(completion.get(name, 1.0))
            entry["cr"] = inp * float(cache_ratio.get(name, 1.0)) if name in cache_ratio else inp
            entry["cw"] = inp
            entry["src"] = "ratio"
        pricing[name] = entry

    # ---------- 写入 ----------
    if not args.dry_run:
        dst.execute("delete from groups")
        for name, g in groups.items():
            dst.execute(
                'insert or replace into groups(name,display_name,ratio,listable) values(?,?,?,?)',
                (name, g["display"], g["ratio"], g["listable"]))

        dst.execute("delete from users")
        for u in users:
            dst.execute(
                """insert into users(id,username,password,display_name,email,role,status,balance,
                   used_balance,"group",aff_code,created_at,last_login_at)
                   values(?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                (u["id"], u["username"], u["password"], u["display_name"], u["email"],
                 remap_role(u["role"]), u["status"], u["quota"] * 2, u["used_quota"] * 2,
                 u["grp"], u["aff_code"], u["created_at"], u["last_login_at"]))

        dst.execute("delete from tokens")
        for t in tokens:
            exp = t["expired_time"]
            if exp is not None and exp < 0:
                exp = 0
            dst.execute(
                """insert into tokens(id,user_id,key,name,status,quota,used_quota,unlimited,
                   "group",model_limits,allow_ips,expires_at,created_at,last_used_at)
                   values(?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                (t["id"], t["user_id"], t["key"], t["name"], t["status"],
                 t["remain_quota"] * 2, t["used_quota"] * 2, t["unlimited_quota"],
                 t["grp"], t["model_limits"], t["allow_ips"], exp or 0,
                 t["created_time"], t["accessed_time"]))

        dst.execute("delete from channels")
        for c in channels:
            dst.execute(
                """insert into channels(id,name,type,base_url,api_key,models,"group",priority,
                   weight,status,setting,model_mapping,tag,created_at)
                   values(?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                (c["id"], c["name"], remap_channel_type(c["type"], c["name"]),
                 (c["base_url"] or "").rstrip("/"), c["key"], c["models"], c["grp"],
                 c["priority"], c["weight"], c["status"],
                 clean_setting(c["setting"], drop_proxy=not args.keep_proxy),
                 "" if (c["model_mapping"] or "").strip() in ("", "{}") else c["model_mapping"],
                 c["tag"] or "",
                 c["created_time"]))

        dst.execute("delete from redemptions")
        for r in reds:
            dst.execute(
                """insert into redemptions(id,key,name,amount,status,created_by,used_by,
                   created_at,redeemed_at,expires_at) values(?,?,?,?,?,?,?,?,?,?)""",
                (r["id"], r["key"], r["name"], r["quota"] * 2, r["status"],
                 r["user_id"], r["used_user_id"], r["created_time"], r["redeemed_time"],
                 r["expired_time"] or 0))

        dst.execute("delete from models")
        for name, e in pricing.items():
            dst.execute(
                """insert into models(name,display_name,input_price,output_price,cache_read_price,
                   cache_write_price,per_request_price,tiers,time_tiers,enabled)
                   values(?,?,?,?,?,?,?,?,?,1)""",
                (name, "", e["input"], e["output"], e["cr"], e["cw"], e["per"],
                 e["tiers"], e["time_tiers"]))

        # 站点选项
        # SelfUseModeEnabled=true 表示 new-api 处于「自用模式」= 不开放注册
        self_use = str(opts.get("SelfUseModeEnabled", "false")).lower() == "true"
        autos = json_opt(opts, "AutoGroups", [])
        default_group = autos[0] if isinstance(autos, list) and autos else next(iter(usable), "")
        site_opts = {
            "register.enabled": "false" if self_use else "true",
            "default.group": default_group,
            "relay.max_retry": str(opts.get("RetryTimes", "2")),
            "site.name": opts.get("SystemName", "九灵中转"),
        }
        for k, v in site_opts.items():
            dst.execute("insert or replace into options(key,value) values(?,?)", (k, v))

        dst.commit()

    # ---------- 对账 ----------
    report.append("=" * 62)
    report.append(f"源库: {args.src}")
    report.append(f"目标: {args.dst}{'  (dry-run，未写入)' if args.dry_run else ''}")
    report.append("-" * 62)
    report.append(f"用户      {len(users):>6}    源余额合计 {src_quota/500000:>12.2f} USD"
                  f"  → 目标 {src_quota*2/1e6:>12.2f} USD")
    report.append(f"          管理员 {sum(1 for u in users if remap_role(u['role']) == 10)} 人，"
                  f"封禁 {sum(1 for u in users if u['status'] != 1)} 人")
    report.append(f"令牌      {len(tokens):>6}    启用 {sum(1 for t in tokens if t['status'] == 1)}，"
                  f"已用额度合计 {sum(t['used_quota'] for t in tokens)*2/1e6:.2f} USD")
    report.append(f"渠道      {len(channels):>6}    启用 {sum(1 for c in channels if c['status'] == 1)}，"
                  f"代理已{'保留' if args.keep_proxy else '清除'}")
    report.append(f"兑换码    {len(reds):>6}    可用 {sum(1 for r in reds if r['status'] == 1)}")
    report.append(f"模型定价  {len(pricing):>6}    表达式 {sum(1 for e in pricing.values() if e['src']=='expr')}，"
                  f"按次 {sum(1 for e in pricing.values() if e['src']=='price')}，"
                  f"倍率 {sum(1 for e in pricing.values() if e['src']=='ratio')}")
    report.append(f"分组      {len(groups):>6}    "
                  f"（其中 {len(auto_groups)} 个由渠道自动补建，倍率按 1.0、不对外展示）")

    tier_models = [n for n, e in pricing.items() if e["tiers"]]
    time_models = [n for n, e in pricing.items() if e["time_tiers"]]
    if tier_models:
        report.append(f"  长度分档: {', '.join(sorted(tier_models))}")
    if time_models:
        report.append(f"  峰谷计价: {', '.join(sorted(time_models))}")

    # 覆盖检查：渠道里有模型但没定价
    priced = set(pricing)
    missing = set()
    for c in channels:
        for m in (c["models"] or "").split(","):
            m = m.strip()
            if m and m not in priced:
                missing.add(m)
    if missing:
        report.append("-" * 62)
        report.append(f"⚠ 以下 {len(missing)} 个模型在渠道里被引用但没有定价，调用将按 0 计费：")
        report.append("  " + ", ".join(sorted(missing)[:30]))
    else:
        report.append("-" * 62)
        report.append("✓ 渠道引用的模型全部有定价")

    # 分组一致性：令牌的分组必须在分组表里
    bad_groups = set()
    for t in tokens:
        g = t["grp"]
        if g and g not in groups:
            bad_groups.add(g)
    for c in channels:
        for g in (c["grp"] or "").split(","):
            g = g.strip()
            if g and g not in groups:
                bad_groups.add(g)
    if bad_groups:
        report.append(f"⚠ 有引用的分组不在分组表里（会路由不到）：{', '.join(sorted(bad_groups))}")
    else:
        report.append("✓ 令牌/渠道引用的分组全部存在")

    print("\n".join(report))


if __name__ == "__main__":
    sys.exit(main())
