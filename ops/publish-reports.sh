#!/usr/bin/env bash
# 把仓库 reports/ 里的日报发布到 nginx 静态目录（http://<IP>:8088/）
# 会自动生成按日期倒序的索引页，跑完即可用手机打开。
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
SRC="$ROOT/reports"
DST=/var/www/reports

mkdir -p "$DST"
chown www-data:www-data "$DST"
chmod 755 "$DST"

# 只发布 html（日报海报），其它东西不进公网目录
find "$SRC" -maxdepth 1 -name '*.html' -exec cp -f {} "$DST/" \;

python3 - "$DST" <<'PY'
import os, sys, html
from datetime import datetime

d = sys.argv[1]
files = sorted((f for f in os.listdir(d) if f.endswith('.html') and f != 'index.html'), reverse=True)
cards = []
for f in files:
    day = f.split('-poster')[0]
    try:
        label = datetime.strptime(day, '%Y-%m-%d').strftime('%Y.%m.%d')
        wd = '一二三四五六日'[datetime.strptime(day, '%Y-%m-%d').weekday()]
        wd = f'星期{wd}'
    except ValueError:
        label, wd = day, ''
    size = os.path.getsize(os.path.join(d, f))
    cards.append(f'''    <a class="card" href="{html.escape(f)}">
      <div class="date">{html.escape(label)}</div>
      <div class="meta">{html.escape(wd)} · 日报海报 · {size // 1024}KB</div>
      <div class="go">打开 →</div>
    </a>''')

page = f'''<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>啾灵 · 日报</title>
<style>
  :root {{ color-scheme: dark; }}
  * {{ box-sizing: border-box; margin: 0; padding: 0; }}
  body {{
    background: radial-gradient(900px 480px at 12% -8%, rgba(56,189,248,.18), transparent 60%),
                radial-gradient(720px 420px at 92% 0%, rgba(167,139,250,.16), transparent 60%), #05070d;
    color: #e2e8f0; min-height: 100vh; padding: 40px 18px 60px;
    font-family: "PingFang SC", "Microsoft YaHei", system-ui, -apple-system, sans-serif;
    display: flex; justify-content: center;
  }}
  .wrap {{ width: 100%; max-width: 620px; }}
  .brand {{ font-size: 11px; letter-spacing: .34em; color: rgba(226,232,240,.5); display: flex; align-items: center; gap: 9px; }}
  .dot {{ width: 7px; height: 7px; border-radius: 50%; background: #5eead4; box-shadow: 0 0 12px #5eead4; }}
  h1 {{ margin: 20px 0 6px; font-size: clamp(30px, 8vw, 44px); font-weight: 900; letter-spacing: -.04em;
    background: linear-gradient(96deg, #fff, #9fd8ff 55%, #c4b5fd);
    -webkit-background-clip: text; background-clip: text; color: transparent; }}
  p.sub {{ color: rgba(226,232,240,.5); font-size: 12.5px; letter-spacing: .12em; margin-bottom: 26px; }}
  .card {{ display: block; text-decoration: none; color: inherit; border: 1px solid rgba(255,255,255,.1);
    background: rgba(255,255,255,.035); border-radius: 16px; padding: 16px 18px; margin-bottom: 10px;
    transition: border-color .15s, transform .15s, background .15s; }}
  .card:active {{ transform: scale(.985); }}
  @media (hover: hover) {{ .card:hover {{ border-color: rgba(94,234,212,.5); background: rgba(94,234,212,.06); }} }}
  .date {{ font-size: 19px; font-weight: 800; letter-spacing: -.01em; }}
  .meta {{ margin-top: 5px; font-size: 11.5px; color: rgba(226,232,240,.45); letter-spacing: .08em; }}
  .go {{ margin-top: 10px; font-size: 11.5px; color: #5eead4; letter-spacing: .18em; }}
  .empty {{ border: 1px dashed rgba(255,255,255,.14); border-radius: 16px; padding: 28px; text-align: center;
    color: rgba(226,232,240,.4); font-size: 13px; }}
  .foot {{ margin-top: 26px; font-size: 10.5px; color: rgba(148,163,184,.4); letter-spacing: .14em; }}
</style></head>
<body><div class="wrap">
  <div class="brand"><span class="dot"></span>啾灵 · 中转站</div>
  <h1>日报</h1>
  <p class="sub">DAILY POSTER ARCHIVE</p>
  {''.join(cards) if cards else '<div class="empty">还没有日报，生成后发布到这里</div>'}
  <div class="foot">当前 {len(files)} 期 · 生成于 {datetime.now().strftime('%Y-%m-%d %H:%M')}</div>
</div></body></html>'''

with open(os.path.join(d, 'index.html'), 'w') as f:
    f.write(page)
print(f'索引已生成：{len(files)} 期')
PY

chown -R www-data:www-data "$DST"
chmod 644 "$DST"/*.html
echo "已发布到 http://$(hostname -I | awk '{print $1}'):8088/"
