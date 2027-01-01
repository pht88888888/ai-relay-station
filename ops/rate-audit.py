#!/usr/bin/env python3
"""渠道毛利体检：按上游真实扣费算每个渠道今天赚不赚钱，倒挂的退出码 2。

用法：python3 ops/rate-audit.py
说明：上游（sub2api 系）不暴露分组倍率，所以不做“标称倍率”对比，
      直接用今日账单 vs 我方收入算实际毛利，更可靠。
"""
import json, os, subprocess, sys

HERE = os.path.dirname(os.path.abspath(__file__))
r = subprocess.run([sys.executable, os.path.join(HERE, "profit-report.py"),
                    "--by", "channel", "--json"], capture_output=True, text=True)
if r.returncode != 0:
    print(r.stderr or r.stdout, file=sys.stderr)
    sys.exit(1)
d = json.loads(r.stdout)
rows = d["rows"]
print(f"== {d['date']} 渠道毛利体检（按上游实际账单）")
print(f"{'渠道':<32}{'请求':>7}{'收入$':>10}{'成本$':>10}{'毛利率':>9}")
print("-" * 70)
bad = []
for x in rows:
    print(f"{x['name'][:30]:<32}{x['requests']:>7}{x['revenue']:>10.2f}"
          f"{x['cost']:>10.2f}{x['margin']*100:>8.1f}%")
    if x["margin"] < 0 and x["revenue"] > 0:
        bad.append(x)
print("-" * 70)
if bad:
    print("!! 倒挂渠道：")
    for x in bad:
        print(f"   渠道 {x['key']} {x['name']}: 收入 {x['revenue']:.2f} 成本 {x['cost']:.2f}"
              f"（{x['margin']*100:.1f}%）")
    sys.exit(2)
print("没有倒挂渠道。")
