# 部署与割接手册

> 自研中转站（Go）替代 new-api 的完整操作流程。目标机器：香港 `<BUILD_IP>`（SSH 38716）。
> 密码存本机 `/root/.relay-hk-pass`（600），不写进仓库。

## 一、拓扑

```
客户 ──TLS──> hk.jiulingssh.xyz (nginx:443) ──> 127.0.0.1:3000 relay ──> 上游 bingshan.xyz / claudex.org
                       │
                       └─ 同一进程内嵌 React 控制台（go:embed dist）
```

- 单二进制，无外部依赖；SQLite 单文件 `/opt/relay/data/relay.db`。
- 割接后 `api.jiulingssh.xyz` 的 A 记录指向本机；`hk.jiulingssh.xyz` 保留作测试入口。
- 目前**不迁移** dsh-web / dichen / dsh-feedback / dsh-pair / dsh-speedtest / sing-box，
  那些继续留在旧机器，与本服务无关。

## 二、目录

| 路径 | 用途 |
|---|---|
| `/opt/relay/bin/relay` | 可执行文件（约 12 MB，前端已内嵌） |
| `/opt/relay/data/relay.db` | 数据库（含 `-wal` / `-shm`） |
| `/opt/relay/deploy/` | systemd / nginx 配置副本 |
| `/etc/systemd/system/relay.service` | systemd 单元 |
| `/etc/nginx/conf.d/relay.conf` | nginx 站点 |
| `/var/log/nginx/relay.log` | 访问日志 |

## 三、日常发布

在本机（`/opt/relay`）改完代码后：

```bash
cd web && bun run build          # 前端（产出 internal/webui/dist）
cd .. && mkdir -p dist && \
  PATH=/usr/local/go/bin:$PATH go build -trimpath -ldflags "-s -w" -o dist/relay ./cmd/relay
bash scripts/deploy-hk.sh        # 推送 + 重启 + 健康检查
```

`scripts/deploy-hk.sh --with-db` 会连数据库一起推（首次部署 / 割接时用）。

本机重启只有 1 秒级中断（`systemctl restart relay`），控制台用户可能看到一次 502。
如果要零中断，可以后续加双实例 + nginx upstream（当前流量小，暂不做）。

### 控制台布局

桌面端以一屏工作台为主：趋势和近期调用并排，管理列表的筛选、表头与分页留在工作区，超出时只滚列表。窄屏切换到独立移动导航；总览、密钥、用量、钱包在底栏，管理入口集中在「更多」，点列表行后在底部面板展开详情。两种布局共用链接、会话与权限，不依赖 UA，也不需要独立域名。

### 控制台背景

默认壁纸随设备自动切换，都是仓库内的本地资源，没有外部图片或 CDN 依赖：

| 设备 | 断点 | 文件 |
| --- | --- | --- |
| 桌面 | 视口 ≥ 768px | `web/public/wallpaper-desktop.webp`（横版 2048×1152） |
| 手机 | 视口 < 768px | `web/public/wallpaper-mobile.webp`（竖版 1152×2048） |

两张图都由 `web/src/index.css` 的 `:root` 与 `@media (max-width: 767.98px)` 里的 `--site-wallpaper` 指定，`--wallpaper-scrim` 是压在图片上的白色遮罩（顶部浅、中部透、底部略深，保证正文对比度）。`web/index.html` 用 `media` 属性预载对应尺寸的图，避免首屏闪白。

换图只要替换这两个文件（保持文件名）或改 `--site-wallpaper` 的 URL，无需动玻璃层。登录后可在顶栏「外观」选择本机 JPG、PNG、WebP 或 AVIF 图片（最大 10 MB），刷新后保留，也可「恢复默认」回到自动切换的默认壁纸；自定义图片保存在当前浏览器（IndexedDB），不上传、不跨设备同步，优先级高于站点默认图。

### 模型广场与分组分类

控制台把「分组」提升成两层：**分类（category）→ 分组（group）**，模型广场、密钥分组选择器、用户分组选择器共用同一棵树。

- 数据：`group_categories(name, display_name, description, icon, sort)` 是新表；`groups` 增加 `category` 列（空串表示未分类）。
- 首次启动 `Store.SeedGroupCategories()` 会按分组名关键词播一套默认分类（GPT / DeepSeek / Claude / Gemini / Grok / 图像生成 / 其他模型），只在 `group_categories` 为空时执行一次，之后完全由管理端维护。
- 管理端入口：站点管理 → 分组与分类（`/admin/groups`）。可新建/改名/换图标/排序/删除分类，给分组设分类、显示名（标题）、倍率与是否对用户可见。删除分类时成员分组自动回到未分类。
- 用户端入口：概览 → 模型广场（`/models`），按分类筛选、搜索，展示 USD / 1M tokens 输入输出与缓存价、按次价、可用分组及其倍率；`groups` 为空的模型标为「暂未开放」。
- 接口：`GET /api/group/list[?all=1]`、`GET /api/group/categories`、`GET /api/model/market`（登录用户）；`POST /api/admin/group/category/save`、`POST /api/admin/group/save`（管理员）。写操作后自动 `Reload()` 重建快照，无需重启。

## 四、割接步骤（用户确认后执行）

**前置**：用户在 `https://hk.jiulingssh.xyz` 测过数据面 + 控制台，确认可用。

```bash
# 1) 从旧机器取一份一致快照（WAL 一起，避免丢最近写入）
#    注意：旧机 /tmp 是 tmpfs 且有清理策略，快照要放 /root；密码在 /root/.newapi-pass
sshpass -f /root/.newapi-pass ssh -p 23493 root@38.55.155.112 \
  'sqlite3 /opt/new-api/one-api.db ".backup /root/cutover.db"'
sshpass -f /root/.newapi-pass scp -C -P 23493 root@38.55.155.112:/root/cutover.db /tmp/cutover.db

# 2) 在旧库上做一次最终迁移（本机）
cd /opt/relay
rm -f data/relay.db data/relay.db-wal data/relay.db-shm
PATH=/usr/local/go/bin:$PATH dist/relay --db data/relay.db --init
python3 scripts/migrate-from-newapi.py --src /tmp/cutover.db --dst data/relay.db
sqlite3 data/relay.db "pragma wal_checkpoint(TRUNCATE);"

# 3) 推送并重启（这一步之后新站数据才与旧站一致）
bash scripts/deploy-hk.sh --with-db

# 4) 切 DNS：api.jiulingssh.xyz 从 38.55.155.112 改到 <BUILD_IP>
set -a; . /root/.cf-credentials; set +a
curl -s -X PATCH -H "Authorization: Bearer $CF_API_TOKEN" -H "Content-Type: application/json" \
  "https://api.cloudflare.com/client/v4/zones/$CF_ZONE/dns_records/21309d0c7ca11a7a05e5dfc4ec2ad316" \
  -d '{"content":"<BUILD_IP>","proxied":false}'

# 5) 香港机补 api 域名的证书（DNS 生效后）
sshpass -f /root/.relay-hk-pass ssh -p 38716 root@<BUILD_IP> \
  'certbot --nginx -d api.jiulingssh.xyz --agree-tos --register-unsafely-without-email --redirect --non-interactive'

# 6) 关键：certbot 会新建一个只 `return 404` 的 api server 块，必须换成反代配置，
#    否则 https://api.jiulingssh.xyz 直接 404。仓库里已备好版本（两个入口共用一个片段）：
sshpass -f /root/.relay-hk-pass scp -P 38716 deploy/nginx-relay-proxy.conf \
  root@<BUILD_IP>:/etc/nginx/snippets/relay-proxy.conf
sshpass -f /root/.relay-hk-pass scp -P 38716 deploy/nginx-relay.conf \
  root@<BUILD_IP>:/etc/nginx/conf.d/relay.conf
sshpass -f /root/.relay-hk-pass ssh -p 38716 root@<BUILD_IP> 'nginx -t && systemctl reload nginx'
```

> 最终形态：`/etc/nginx/conf.d/relay.conf` 里 80 端口统一跳 HTTPS，443 有两个 server 块
> （`hk.jiulingssh.xyz` / `api.jiulingssh.xyz`），各自证书，正文都 `include /etc/nginx/snippets/relay-proxy.conf`。
> 以后 certbot renew 只续证书不改结构；如需再加域名，复制一个 server 块并换证书路径即可。

⚠️ 第 3 步到第 4 步之间是**双写空窗**：新站已经在跑但流量还打向旧站。
这段时间旧站产生的余额变动/日志不会进新站。所以要**先停写入再切**，或者切完后重跑一次迁移
（差额窗口一般只有几分钟，把 `logs` 差异补进去的意义不大；余额差异如果有就手工调）。

**推荐顺序**：通知用户停用 → 迁移 → 推库 → 切 DNS → 立即用真实 key 打一条请求验证 → 放开。

### 割接记录（2026-11-24 09:07–09:18）

- 快照：旧机 `one-api.db` 711 MB → `/root/cutover.db`，`scp -C` 30 秒拉回本地。
- 迁移：372 用户 / 余额合计 $101,468.52 / 561 令牌 / 23 渠道 / 397 兑换码 / 65 模型 / 15 分组。
- 新库 356 KB（不含历史 logs，属预期：新站从 0 开始记调用）。
- 推库后香港站 `/healthz`：23 渠道、561 令牌；用旧库真实 key 打 `/v1/models` 200、`/v1/chat/completions` 200 并落库 2 条日志。
- DNS：`api.jiulingssh.xyz` A 记录 `38.55.155.112` → `<BUILD_IP>`（TTL 120，未开代理）。
- 证书：`certbot --nginx -d api.jiulingssh.xyz` 签发成功；随后用上面的第 6 步替换掉 certbot 的 404 块。
- 备份：旧机仍保留 new-api 全量库；香港机 `relay.db.bak-11240113`、`/root/relay.conf.pre-cfcut-11240918`。

### 回滚

```bash
# DNS 切回美国机
curl -s -X PATCH -H "Authorization: Bearer $CF_API_TOKEN" -H "Content-Type: application/json" \
  "https://api.cloudflare.com/client/v4/zones/$CF_ZONE/dns_records/21309d0c7ca11a7a05e5dfc4ec2ad316" \
  -d '{"content":"38.55.155.112","proxied":false}'
```

旧栈一直保留（`new-api.service` 不动），随时能切回去。注意：**新站运行期间的消费不会回流到旧站**，
回滚后需要按新站 `logs` 手工补余额。

⚠️ 旧栈运维纪律仍然有效：不要 `systemctl restart new-api`（单实例重启会 502），
用 `ops/hot-reload.sh` / `ops/zero-downtime-deploy.sh`。

## 五、迁移脚本的口径

```bash
python3 scripts/migrate-from-newapi.py --src <one-api.db> --dst <relay.db> [--dry-run]
```

| new-api | relay |
|---|---|
| `users.quota`（1 USD = 500000） | `users.balance` = quota × 2（µ$） |
| `users.used_quota` | `users.used_balance` = ×2 |
| `users.role` 100/10/1 | 10（管理员）/10/1（普通） |
| `tokens.key`（48 字符裸 key） | 原样，客户端仍用 `sk-<key>` |
| `tokens.remain_quota` | `quota` ×2；`unlimited_quota=1` → `unlimited=1` |
| `tokens.expired_time = -1` | `expires_at = 0`（永不过期） |
| `channels.type` 1 / 14 / 24 | `openai` / `anthropic` / `openai` |
| `channels.setting.proxy` | **默认清除**（新站直连，见下） |
| `ModelRatio` r | 输入价 = r × 2 ($/M) |
| `CompletionRatio` q | 输出价 = 输入价 × q |
| `CacheRatio` q | 缓存读价 = 输入价 × q |
| `ModelPrice` p | `per_request_price` = p |
| `billing_expr` 长度分档 | `tiers` JSON |
| `billing_expr` 峰谷 | 谷时价 + `time_tiers` JSON（倍率 = 峰/谷） |
| `GroupRatio` | `groups.ratio` |
| `SelfUseModeEnabled` | `register.enabled`（自用模式 → 关闭注册） |
| `AutoGroups[0]` | `default.group` |

`--dry-run` 会输出对账报告：人数、余额合计、渠道数、定价数、**渠道引用但没定价的模型**、
**引用了但不存在分组**。这三项必须全绿才能割接。

### 关于上游代理

旧站所有 bingshan 渠道都配了 `proxy: socks5://127.0.0.1:1080`，因为**美国机到上游丢包 25%–77%**。
新站整机就在香港（`ping bingshan` 0% 丢包），代理没有意义且会多 1.1 秒，所以迁移时清掉。
`--keep-proxy` 可保留（将来若要迁到非香港机器再用）。

## 六、运维速查

```bash
systemctl status relay
journalctl -u relay -f
curl -s localhost:3000/healthz | python3 -m json.tool   # 快照里的渠道/模型/令牌数

# 改 options 类配置（站点名、默认分组、注册开关）
sqlite3 /opt/relay/data/relay.db "insert or replace into options(key,value) values('site.name','啾灵');"
systemctl restart relay     # 或等 60 秒自动 reload

# 备份
sqlite3 /opt/relay/data/relay.db ".backup /root/relay-$(date +%m%d%H%M).db"
```

## 七、证书

`hk.jiulingssh.xyz` / `api.jiulingssh.xyz` 都用 Let's Encrypt，`certbot.timer` 自动续期。
检查：`certbot certificates`。
Cloudflare 上这两个记录必须保持**灰云（proxied=false）**，否则 HTTP-01 校验会被代理挡住。

## 八、还没做的

- 上游渠道余额自动查询（`channels.balance` 列已留，未接）
- 利润看板（旧站的 `ops/profit` 依赖 oldstack 的 `logs` 表，需要重写口径）
- 双实例零中断发布
- 限流（当前无令牌级 QPS 限制，并发靠上游兜）

## 六、协议透传与验收记录（2026-11-23 实测）

### Anthropic 协议渠道必须原生透传

渠道 `type=anthropic`（上游本身就是 `/v1/messages`）**不能**先转成 OpenAI 再发，
否则上游返回 `cross_protocol_conversion_disabled`。实现：`internal/api/messages.go` 的
`relayAnthropicNative()` —— 只把请求体的 `model` 字段换成上游模型名（含 model_mapping），
其余字节原样转发到 `{base_url}/v1/messages`，认证用 `x-api-key` + `anthropic-version: 2023-06-01`。

计费用的 usage 从上游事件里抽：`message_start.message.usage.input_tokens`（含
`cache_read_input_tokens` / `cache_creation_input_tokens`）+ `message_delta.usage.output_tokens`，
两者是**合并**关系，见 `internal/relay/relay.go` 的 `applyUsage`，单测在 `relay_test.go`。

### 已验收矩阵（hk.jiulingssh.xyz，正式迁移数据）

| 场景 | 结果 |
|---|---|
| `/v1/chat/completions` 非流式（deepseek-flash） | 200，35/59 tokens，22 µ$ |
| `/v1/chat/completions` 流式 | 200，11 帧，首字 1.9 s |
| `/v1/chat/completions` 5 并发流式 | 5/5，首字节 2.96–4.58 s，relay 自身 CPU 0% |
| `/v1/messages` 非流式（claude-fable-5） | 200，14/4 tokens，272 µ$（=340×0.8 分组倍率） |
| `/v1/messages` 流式（原生透传） | 200，`event:` 帧完整，18/61 tokens，2584 µ$ |
| `/v1/chat/completions`（gemini-4-carbon，按次阶梯） | 200，29 860 µ$ = $0.02986（t1 档） |
| `/v1/models` | 200，按分组返回可用模型 |
| `/user/balance`（DeepSeek 兼容） | 200，`total_balance` 两位小数字符串 |
| 新建密钥后立刻调用 | 200（handler 内同步 `Reload()`，无需等 60 s 定时器） |

> 注意：控制台 `/api/token/create` 返回的 `key` **已经带 `sk-` 前缀**，直接使用即可；
> 再拼一次 `sk-` 会得到 `sk-sk-…` 而报 `invalid_api_key`。

### 尚未验收

- `/v1/responses` 走 Anthropic 渠道（需上游放开跨协议，或被路由到 OpenAI 渠道）
- `/v1/images/generations`（claudex 按张计费，单张上游成本 $0.03，留到切换后按需验）
- 上游余额自动查询（`channels.balance` 列已留，未接）

## 通知公告（2026-11-24）

管理端左侧「站点管理 → 通知公告」发布，用户在控制台顶部铃铛里看到未读，置顶的还会在首页出一条横幅。

- 数据表：`announcements`（标题/正文/级别/状态/置顶/有效期）、`announcement_reads`（用户已读回执）。
  `schema.sql` 里是 `CREATE TABLE IF NOT EXISTS`，升级时重启服务即自动建表，无需手工迁移。
- 状态：`1=已发布 0=草稿 2=已下线`；用户端只取 `status=1` 且未过期（`expires_at=0` 表示长期）。
- 级别 `info/success/warn/danger` 只影响前端配色，不参与业务判断。
- 接口：`GET /api/announcements`、`POST /api/announcements/read {ids|all}`；
  管理端 `GET /api/admin/announcements`、`POST /api/admin/announcement/save`、`POST /api/admin/announcement/delete`。
- 已读策略：打开通知面板 1.2s 后自动把当前可见的标为已读（留时间看清未读高亮）；也可以点「全部已读」。
- 注册：`register.enabled` 控制自助注册开关，关闭时登录页注册 tab 变灰并提示联系管理员；
  `register.gift_quota`（µ$）为注册赠送额度，0 表示不送。

## 旧站日志导入（2026-11-24）

割接后新站日志从 0 开始，客户看不到历史用量。用 `scripts/import-newapi-logs.py` 把老 new-api 的 `logs` 导进来。

```bash
# 1) 老机器导出（-csv 必须加，默认分隔符是 |）
sqlite3 -csv /opt/new-api/one-api.db "select id,user_id,created_at,type,username,token_name,model_name,quota,
  prompt_tokens,completion_tokens,use_time,ifnull(is_stream,0),ifnull(channel_id,0),ifnull(channel_name,''),
  ifnull(token_id,0),ifnull(\"group\",''),ifnull(ip,''),ifnull(request_id,''),ifnull(content,'')
  from logs order by id;" | gzip -1 > /root/legacy-logs.csv.gz

# 2) 传过去，先 dry-run
scp -P 38716 legacy-logs.csv.gz root@<hk>:/root/
python3 scripts/import-newapi-logs.py --csv /root/legacy-logs.csv.gz --db /opt/relay/data/relay.db --dry-run

# 3) 正式导入（幂等：request_id 已存在会跳过；写完打 options 标记 migrate.newapi_logs）
python3 scripts/import-newapi-logs.py --csv /root/legacy-logs.csv.gz --db /opt/relay/data/relay.db
systemctl restart relay     # 让补扣后的余额生效
```

口径：
- 金额换算：老库 `quota` 500000 = 1 USD，新站 µ$ → `cost = quota * 2`。
- 只导 `type=2`（消费）；`type=1`（充值）跳过，余额已随用户表迁移。
- **割接时刻（默认 1795482515 = 2026-11-24 09:08:35）之后的老站调用要补扣**：余额是割接前快照，
  这批调用扣在了老库上；脚本会 `users.balance -= cost`、`used_balance += cost`、`tokens.used_quota += cost`。
- 实测 377,153 行 / 10 秒 / 库从 1.6 MB 涨到 121 MB。

## 用量统计（服务端聚合）

导入后日志有几十万行，不能再「拉最近 N 条在前端求和」。现在：

- `GET /api/user/stats?start=&end=&model=&token_id=&buckets=1&tz=28800`
  → `{totals, today, buckets:{daily[], hourly[]}}`，桶的 `t` 是该桶的本地整点/零点 epoch。
- `GET /api/admin/stats` 同参数，全站口径（可加 `group`、`status`）。
- **时区**：香港机器是 UTC，若按服务器本地日切，「今天」会在北京时间 08:00 才翻页。所以前端统一传
  `tz=-(new Date().getTimezoneOffset())*60`，服务端按这个偏移分桶与计算今日零点。已把机器时区改成 Asia/Shanghai 兜底。
- 覆盖索引 `idx_logs_stat_time` / `idx_logs_stat_user` 让聚合走索引扫描（380k 行下用户统计 ~16 ms，
  已加 15 秒内存缓存，重复刷新 1 ms）。
