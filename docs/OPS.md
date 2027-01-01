# 运维手册

## 1. 日常巡检（1 分钟）

```bash
bash ops/health.sh
```

输出：公网/本机健康、当前槽位、两个槽位进程、DB 大小、今日请求量、上游余额。

手工版：

```bash
curl -fsS https://api.jiuling.cloud/healthz
systemctl is-active relay-cloud-blue relay-cloud-green
cat /mnt/data/relay/state/active; cat /etc/nginx/snippets/relay-cloud-upstream.conf
uptime; free -m; df -h /
tail -50 /var/log/relay-cloud-deploy.log
```

## 2. 日志

| 日志 | 内容 |
|---|---|
| `journalctl -u relay-cloud-green -f` | 应用日志（JSON，含请求/错误/结算） |
| `/var/log/nginx/relay-cloud.log` | 访问日志（`/healthz` 不打） |
| `/var/log/nginx/relay-cloud.error.log` | nginx 错误 |
| `/var/log/relay-cloud-deploy.log` | 蓝绿部署/排空记录 |
| `logs` 表 | 每笔请求（含 token/耗时/成本/上游错误） |

常用：

```bash
journalctl -u relay-cloud-green --since '10 min ago' -p warning --no-pager
sqlite3 -readonly /mnt/data/relay/data/relay.db \
 "select datetime(created_at,'unixepoch','+8 hours') t, model, status, cost/1e6 usd, error
  from logs where status!=1 order by id desc limit 20;"
```

## 3. 数据库

- 位置：`/mnt/data/relay/data/relay.db`（WAL：`-wal`/`-shm` 同目录）。
- 只读查询：`sqlite3 -readonly ...`。
- 写操作：先备份，再写，写完触发 Reload（管理端接口会）；直接改库后如果界面没变化，说明快照没重载。

### 备份

```bash
bash ops/backup-db.sh            # → /mnt/data/relay/backups/relay-YYYYmmdd-HHMM.db，保留 14 份
sqlite3 /mnt/data/relay/backups/relay-xxxx.db 'pragma integrity_check;'
```

已装 `relay-cloud-backup.timer`（每天 04:10，见 `deploy/systemd/relay-cloud-backup.*`）。

### 异地备份（踏板机 hk2）

本机失联/整机故障时，本地备份一起没了，所以每天再推一份到踏板机：

```bash
bash ops/backup-offsite.sh      # 库 + git bundle + 配置凭据 → hk2:/root/relay-dr
bash ops/backup-status.sh       # 看新鲜度（>30h 退出码 1）
```

- 自动：`relay-cloud-backup-offsite.timer` 每天 04:30（本地 04:10 备份之后，90 分钟内已备份则直接复用）。
- 远端结构：`db/`（保留 30 份，~100MB/份）、`meta/`（凭据+nginx+证书+systemd+ops，14 份）、`repo/`（git bundle，14 份）。
- 每份都做 sha256 比对 + 远端 `gzip -t`；失败时 systemd 单元标红（`journalctl -u relay-cloud-backup-offsite`）。
- 恢复步骤写在远端 `/root/relay-dr/README.md`；2026-12-09 已演练：解库 434MB、`integrity_check=ok`、冷启动 `:3999` 正常。
- 注意：`meta/` 内含上游密码、SSH 私钥、证书私钥，远端目录必须 `700`。

### 恢复

```bash
systemctl stop relay-cloud-blue relay-cloud-green
cp /mnt/data/relay/backups/relay-<要的>.db /mnt/data/relay/data/relay.db   # 或用 sqlite3 .restore
rm -f /mnt/data/relay/data/relay.db-wal /mnt/data/relay/data/relay.db-shm
systemctl start relay-cloud-green   # 起当前槽位
curl -fsS http://127.0.0.1:3101/healthz
```

## 4. 槽位与排空

```bash
cat /mnt/data/relay/state/active                 # 当前对外
bash /mnt/data/relay/scripts/blue-green.sh --drain-only 3100 blue   # 手工排空旧槽位
```

发布后如果 `systemctl is-active relay-cloud-blue relay-cloud-green` 两个都 active，说明排空没跑完或失败：
先看 `/var/log/relay-cloud-deploy.log`，确认旧槽位 `inflight=0` 后手工 stop。

> 长推理在途时排空会变慢：单请求总时限现在是 `relay.upstream_timeout_seconds`（默认 900s），
> 旧槽位有流式长请求时会一直等到它结束（脚本最多等 900s）。这是正常现象，不要 kill 旧槽位，
> 否则正在生成的用户会被切断。

## 5. 健康与容量

- `/healthz` 字段：`channels`（启用渠道）、`models`、`tokens`、`cooldown`（熔断中渠道数）、`inflight`、`version`、`loaded_at`。
- `cooldown>0` 表示有渠道被熔断，查 `logs` 最近 5 分钟错误或渠道设置。
- 磁盘告警线：剩余 <5GB 时清理 `incoming/`、旧 `bin/relay.pre-*`、`backups/`（保留最近 7 天）。
- 内存：正常每槽位 30–60MB，load <1。

## 5.1 关键运行选项（options 表）

管理端「选项」或 `POST /api/admin/option/save` 设置；改完自动 Reload。

| 选项 | 默认 | 说明 |
|---|---:|---|
| `relay.upstream_timeout_seconds` | 900 | 单请求上游总时限（含长推理）；客户端断开后的排空另算 |
| `relay.drain_seconds` | 180 | 客户端断开后继续读上游的窗口，用来拿到 usage 正常计费 |
| `relay.stream_idle_seconds` | 180 | 流式空闲超时（渠道 `setting.timeout_seconds` 可覆盖，Kimi 600s） |
| `relay.first_byte_timeout_seconds` | 30 | 上游已回头但一个字节都不吐的容忍时限 |
| `relay.first_content_timeout_seconds` | 0（关闭） | 上游有头无正文的保护，可按渠道 `setting.first_content_timeout_seconds` 开 |
| `relay.max_retry` | 2 | 总尝试次数 = max_retry + 1 |

注意：2026-12-15 前总时限也按 `drain_seconds`（180s）算，超过 3 分钟的 max-effort 长推理会被硬切；现在已分离。

## 6. nginx

```bash
nginx -t && nginx -s reload
tail -20 /var/log/nginx/relay-cloud.error.log
```

本副本单一入口 `api.jiuling.cloud` 使用 `snippets/relay-cloud-proxy.conf`（600s 读超时、关 buffering、SSE）；其中 `/_relay_mail/(pull|ack)` 仅允许邮局 IP `<PROD_IP>`，由 hkcn2-50m 的 `relay-post.service` 带 Bearer token 调用。

## 7. 证书

```bash
certbot certificates
certbot renew --dry-run
```

续期后 `systemctl reload nginx`（certbot 的 deploy hook 已处理）。若 certbot 新建了只返回 404 的 server 块，用 `ops/install-config.sh` 回装 `deploy/nginx/relay-cloud.conf`。

## 8. 上游余额与成本

```bash
python3 ops/profit-report.py [--by channel]   # 今日收入/成本/毛利（按模型/渠道）
python3 ops/rate-audit.py        # 按今日上游实际账单算渠道毛利（负数=倒挂，退出码 2）
```

上游账号与接口见 [UPSTREAM.md](UPSTREAM.md)；计费口径见 [PRICING.md](PRICING.md)。

### 管理后台：财务总览（2026-12-25）

- 入口：左侧 **站点管理 → 财务总览**（`/admin/finance`），默认 `Asia/Shanghai` 今天；页面包含今日净利润/毛利润/上游消耗/用户卡余额、利润构成、新旧站明细、三家上游余额与当日成本。
- 接口 `GET /api/admin/finance-overview`（管理员），可选 `?date=YYYY-MM-DD`、`?refresh=1`。服务端 15 秒缓存；点「刷新」强制实时查三家上游；数据不完整时不缓存并在页面显示警告。
- 口径与 `ops/profit-report.py` 一致：收入取两站 `logs.cost`，净收入/净成本剔除 `user_id=1` 自用；上游为 Bingshan 主站/Zhenghui/Claudex 整账号账单，自用成本按渠道 key 的 base 用量分摊；卡余额 = 两站普通用户（`role!=10`）余额 − 三家上游余额，管理员余额单列并剔除。
- 旧站库只读 `/opt/relay/data/relay.db`（可用 `RELAY_FINANCE_OLD_DB` 覆盖）；新站实时 DB。上游 key 映射优先 `key_prefix`，减少估算；`complete=false` 表示缺站/缺上游/缺 key 成本。
- 验证见 [CHANGELOG.md](CHANGELOG.md) 2026-12-25 条目；全量 `go test ./...` 通过。

### 管理后台：上游余额与 zhenghui 充值

- **连通性**页（`/admin/health`）顶部「上游余额」：并行查 bingshan_vip（显示 Bingshan VIP）/ zhenghui / claudex，60 秒缓存，可点刷新；单家失败只标红该行。2026-12-15 17:00 后旧 bingshan 主站账号与渠道已全部下线/删除，后台只显示 Bingshan VIP / zhenghui / claudex 三家。
- **Bingshan VIP / zhenghui** 行都有「充值」：填 USD 金额 + 支付宝/微信 → 后端调对应站点的 `/api/v1/payment/orders` 生成**支付二维码 / 链接**；zhenghui 手续费 1.5%，Bingshan VIP 手续费 0%，订单 30 分钟有效。
- 生成订单只创建待支付单、不扣款；扫码支付完成后点面板「刷新」看新余额。
- 接口：`GET /api/admin/upstream-balance?refresh=1`、`GET /api/admin/upstream-recharge/options?provider=bingshan_vip|zhenghui`、`POST /api/admin/upstream-recharge/order`（body 带 `provider`）；凭据读 `/root/.upstream-creds.json`。
- 注意：当前 zhenghui 是 DeepSeek 0.05 / 0.6 官key / Grok 的主要上游，余额低于 $15 就该关注，低于 $5 尽快充。

## 8.1 出口踏板（香港 hk2）

2026-12-22 起，Bingshan 渠道使用主站 `bingshan.xyz`（当次解析 `109.72.118.30`），BS VIP `nb.vip.bingshan.xyz` / `93.177.76.211` 已停用。出口踏板 hk2（<BACKUP_IP>）保留；线路探测与智能路由已改到主站：`直连上游` ping `bingshan.xyz`，`踏板→上游` 经代理请求 `https://bingshan.xyz/api/v1/keys`（401/200 都算通）。旧 VIP 探测历史与 `net.pedal_upstream_url` 的 VIP 地址已清理。

- **踏板**：hk2 上跑 Squid 5.9，`http_port 3128`，Basic 认证 + 仅允许 `<BUILD_IP>` 发起。
- **凭据**：`/root/.pedal-cred`（600，用户名固定 `relay`）；服务端密码在 hk2 的 `/etc/squid/passwd`。
- **接线**：写进渠道 `setting.proxy`，形如 `http://relay:<pw>@<BACKUP_IP>:3128`；Reload 后生效，无需重启。
- **验收**：本机 `ss -tn | grep <BACKUP_IP>:3128` 有 ESTAB；hk2 上 `ss -tn | grep '<当日 bingshan.xyz 解析 IP>:443'` 数量一致。
- **回滚**：把 `setting.proxy` 删掉等 60s 热加载即可，不涉及重启。
- 注意：踏板只解决「我们→上游」这段丢包，上游自身慢/503/香港边缘 504 它救不了。

### 智能路由（自动切直连/踏板）
- 脚本：`ops/smart-route.py`，systemd 定时器 `relay-cloud-smart-route.timer` **每 60 秒**跑一次。
- **粘性策略**：当前线路健康就不动，坏了才对比另一条。
- 判据（最近 10 分钟聚合丢包）：
  - 健康 = 丢包 ≤ 10%（走踏板时还要求 `我们→踏板` ≤ 25%）；
  - 当前线路健康 → 保持，不管另一条多好；
  - 当前线路不健康 → 另一条健康就切过去；两条都不健康 → 保持。
- 切换后 **5 分钟防抖**，避免来回抖。
- 状态：`/mnt/data/relay/state/smart-route.json`；切换日志：`/var/log/relay-cloud-route.log`。
- 探测目标（`net_probes` 表，2026-12-22 09:13 改到当前主站）：`直连上游`(ping bingshan.xyz)、`我们→踏板`(ping <BACKUP_IP>)、
  `踏板→上游`(经代理打 8 次 `https://bingshan.xyz/api/v1/keys`，401/200 都算通)、`对照 8.8.8.8`。旧 VIP `93.177.76.211` / `nb.vip.bingshan.xyz` 探测行已清理。
  踏板地址与凭据放在 `options` 表：`net.pedal_proxy` / `net.pedal_upstream_url`。

## 9. 应急

| 症状 | 先做什么 |
|---|---|
| 502/504 大面积 | `ops/health.sh` → `journalctl -u relay-<active> -n 100` → 上游状态；必要时 `--rollback` |
| 上游全挂 | 管理端禁用渠道或调 priority；`/healthz` 看 cooldown |
| 数据库锁/写入失败 | 查 `lsof relay.db`；重启当前槽位；用备份恢复 |
| 磁盘满 | 清 `incoming/`、`bin/relay.pre-*`、旧备份、journal（`journalctl --vacuum-size=500M`） |
| 误改配置 | `git -C /mnt/data/relay-workspace checkout -- deploy/` → `ops/install-config.sh` |

## 10. 注册、邮件、找回密码与在线充值运维（2026-12-18 接入；2026-12-19 补充找回密码）

### 日常检查

```bash
# 中转站与新版接口
curl -fsS https://api.jiuling.cloud/healthz
bash ops/health.sh

# 验证码邮局（另一台主机）
ssh hkcn2-50m 'systemctl is-active relay-post; journalctl -u relay-post -n 30 --no-pager'

# 邮件队列与验证码（注册 / 找回密码 / 余额提醒）
sqlite3 -readonly /mnt/data/relay/data/relay.db   "select count(*) from mail_jobs; select email,used,attempts from email_codes order by id desc limit 5; select email,expires_at,used,attempts from password_reset_codes order by id desc limit 5; select provider,below,datetime(last_sent_at,'unixepoch','+8 hours') last_sent from balance_alert_state;"

# 最近充值订单
sqlite3 -readonly /mnt/data/relay/data/relay.db   "select datetime(created_at,'unixepoch','+8 hours') t,id,user_id,cents,method,status,trade_no from topups order by created_at desc limit 20;"
```

### 关键路径与凭据

| 项目 | 位置 / 说明 |
|---|---|
| 商户凭据 | `/mnt/data/relay/state/mapay.json`（0600，`{"pid","secret"}`），从本机 `/etc/credstore.encrypted/harbor-mapay` 解封；与泊岸共用商户 |
| 邮件 token | hkcn2d `/mnt/data/relay/state/mail_token`（0600）＝ hkcn2-50m `/etc/credstore.encrypted/relay-post`（`systemd-creds encrypt --with-key=host --name=relay-post`） |
| 邮局程序 | hkcn2-50m `/opt/apps/relay-post/relay_post.py`，systemd `relay-post.service`；仓库 `deploy/post/relay_post.py`、`deploy/systemd/relay-post.service` |
| nginx 白名单 | `snippets/relay-cloud-proxy.conf`：`/_relay_mail/(pull|ack)` 仅 `allow <PROD_IP>; deny all;` |
| 发件人 | `noreply@xn--x0r804d.xyz`（啾灵.xyz，50m Postfix + OpenDKIM，固定模板 `register` / `reset` / `balance`） |
| 支付开关 | `options.payment.enabled` 默认 true（无凭据自动未开放）；关闭后停新下单，回调/查单仍可用 |
| 计费口径 | 1 元 = 1 美元额度，`micros = cents × 10000`，入 `users.balance`（µ$）；单笔 1–200 元，单用户当日 ≤ 500 元 |

### 故障排查

| 症状 | 先做什么 |
|---|---|
| 注册/找回密码收不到验证码 | 先看 50m `journalctl -u relay-post`：`template submission unconfirmed` 多为 50m 主机侧发送上限（500 封/日、20 封/分钟）或本机 MTA 拒收；再确认 nginx 已加载 `/_relay_mail/*` 白名单、`mail_token` 与 50m 凭据一致、50m 能出站访问 `https://api.jiuling.cloud`，以及 `mail_jobs` 是否积压。找回密码接口对未注册/禁用邮箱也返回成功，查不到 `mail_jobs` 时先确认用户邮箱确实已注册 |
| 发送验证码提示“发送过于频繁” | 注册与找回密码均按邮箱限制 60 秒间隔、每小时 5 次；等窗口或换邮箱；不会绕过既有记录 |
| 支付后余额未变 | 先让用户在充值页点「我已支付，查单」，或管理员确认订单后调 `POST /api/topup/check`；`topups.status=pending` 时看码支付后台是否已收款、`trade_no` 与金额；确认 nginx 能收到 `POST /api/payment/mapay/notify`（查 /var/log/nginx/relay-cloud.log） |
| 充值页显示“在线充值暂未开放” | 检查 `/mnt/data/relay/state/mapay.json` 是否存在且 0600、内容为合法 JSON（`pid` 数字、`secret` ≥16 位）、`options.payment.enabled` 非 `false`；改完走蓝绿发布或 Reload |
| 回调返回 fail | 检查 `name` 是否仍为「啾灵 API 调用额度」、订单是否 `JL` 开头、金额/方式是否与订单一致；不要把回调体打入公网日志 |
| 邮局 CPU 偏高 | 确认 50m `/opt/apps/relay-post/relay_post.py` 中有 `job is None → time.sleep(1)`（无任务时不要空转）；改完重启 `relay-post` |

### 改凭据 / 换机

```bash
# 1) 重签 mapay 凭据：在 hkcn2d 解封并写入 state（不要回显内容）
systemd-creds decrypt /etc/credstore.encrypted/harbor-mapay - > /mnt/data/relay/state/mapay.json
chmod 600 /mnt/data/relay/state/mapay.json
# 注意：解封文件包含 pid/secret，key 名是 {"pid","secret"}

# 2) 重签邮件 token（会令旧 token 立即失效，需同步更新 50m 凭据）
python3 -I -c 'import secrets;print(secrets.token_hex(32))' > /mnt/data/relay/state/mail_token
chmod 600 /mnt/data/relay/state/mail_token
# 把 token 通过 stdin 交给 50m 的 systemd-creds encrypt --with-key=host --name=relay-post - /etc/credstore.encrypted/relay-post
# 再 systemctl restart relay-post

# 3) 发布：先备份库，再走蓝绿
bash ops/backup-db.sh && bash ops/release.sh
```

> 严禁在聊天、日志、截图、git 中出现 pid/secret/token 明文；上述步骤只在主机受限环境内操作。
