# 故障排查库

## 一、入口层

### 502 Bad Gateway / 504
1. `bash ops/health.sh`：本机槽位是否活着？
2. `cat /mnt/data/relay/state/active` 与 `cat /etc/nginx/snippets/relay-cloud-upstream.conf` 是否一致？
3. `journalctl -u relay-<active> -n 100 --no-pager`。
4. 上游是否超时：`sqlite3 -readonly ... "select error,count(*) from logs where status!=1 group by 1 order by 2 desc limit 5;"`。

> 2026-12-15 起，上游 Cloudflare/nginx 的 502/504 HTML 错误页对外会收敛为「上游返回 HTTP 504 错误页」，
> `logs.error` 里仍是原始 HTML。看到这个文案说明是**上游**回源/网关失败，不是本站。

### 流式中途断 / 客户端报 malformed server-sent event JSON
特征：客户端报 OpenAI SDK `malformed server-sent event JSON`、`Could not parse message into JSON`、
`stream ended without finish_reason`；或 `logs` 里 `status=2`、`error` 为「上游流没有用量信息，未计费」/
「上游流中断（未完成），未计费」。

排查顺序：
1. `logs` 看 `duration_ms`、`first_token_ms`、`channel_name`、`error`。
   - `first_token_ms=0` 且 60–110s：上游收下请求后没有吐正文就断流（bingshan ChatGPT 组30/37 常见）。
   - 30s/180s/900s 整点：对照 [OPS.md](OPS.md) 的选项表，确认是哪个超时。
2. ChatGPT 的 FAST / Plus / Pro 三个组目前都只有 bingshan 单渠道（组 37/24/30），上游断流时组内没有别的渠道可切；
   只能等上游恢复或把用户换到别的分组/上游。
3. bingshan 返回的 502/504 HTML 已在日志里保留原文、对客户端收敛成短文案；组 24/30/37 的 502 属于上游自身故障。
4. 自 2026-12-15 起：
   - `CopySSEFilter` 只转发完整 SSE 行，半截 JSON 直接丢弃（修复 `malformed server-sent event JSON`）；
   - responses / chat 上游「无正文、无 usage」会先同渠道重试一次再换渠道；
   - 已吐过正文后被掐断时**不再伪造** `finish_reason`/`[DONE]`，客户端会识别成流中断并重试；
   - 总时限 `relay.upstream_timeout_seconds` 默认 900s，`drain_seconds`（180s）只管客户端断开后的排空。
5. 如果日志里出现 `responses 流无正文、无 usage，换渠道重试` 说明新逻辑已生效；最终仍失败再查上游。

### 客户端报 Insufficient Balance（但中转站日志查无此请求）
- 本站余额不足：HTTP 403，`type=insufficient_quota`，文案是中文「账户余额不足，请先充值」，`request_id` 是 32 位 hex，在 `logs` 能查到。
- `Insufficient Balance`（英文大写、UUID 形式 `request_id`）是 **DeepSeek 官方 API 的计费错误**；常见于 DSH
  切换模型时用「切换前的模型」做上下文压缩（compaction），而切换前的 `deepseek-official` 账号没余额了。
- 处理：给 DeepSeek 官方账号充值，或把 DSH 的 summarization/compaction 配置指向 `jiuling/...`，或新开会话/清空上下文再切。

### 全站成片失败，但 health.sh 全绿（上游边缘挂了）
特征：日志里 `status=2` 的记录成批出现，`error` 是 `nginx 504 Gateway Time-out` 的 HTML、`502 Bad Gateway` 的 HTML，
或 `stream error: ... INTERNAL_ERROR; received from peer`；`duration_ms` 集中在 ~15000（上游 nginx 超时）；
`channel_id=0`、`cost=0`（没走到计费）。`/healthz` 照样绿，因为它只验证进程和配置，**不探上游**。

排查（2026-11-28 实录，bingshan 的 HK 边缘 `hk.bingshan.xyz` 整体挂掉）：
```bash
# 1. 哪个上游域名在挂
sqlite3 -readonly /mnt/data/relay/data/relay.db \
 "select channel_name, substr(error,1,60), count(*) from logs
  where status=2 and created_at>strftime('%s','now')-900 group by 1,2 order by 3 desc;"
# 2. 直连对比：主域正常、hk 边缘 TLS 后空回复 / h2 PROTOCOL_ERROR
curl -sS --http1.1 -m 15 -o /dev/null -w '%{http_code} %{time_total}\n' https://hk.bingshan.xyz/api/v1/keys
curl -sS --http1.1 -m 15 -o /dev/null -w '%{http_code} %{time_total}\n' https://bingshan.xyz/api/v1/keys
```
修复：把所有该上游渠道的 `base_url` 切到可用入口，等 60s 自动 Reload（**不要重启**，会断 SSE）：
```bash
sqlite3 /mnt/data/relay/data/relay.db \
 "update channels set base_url='https://bingshan.xyz' where base_url='https://hk.bingshan.xyz';"
curl -sS http://127.0.0.1:3100/healthz   # 看 loaded_at 是否更新
```
切完用站长 token（`tokens.id=800`）发一条流式请求验收，再看 `logs` 分钟级成功率回到基线。

### /healthz 超时
- 槽位进程卡死：`systemctl status relay-<c>`；`--rollback` 切到另一槽位。
- DB 锁：`lsof /mnt/data/relay/data/relay.db`，必要时重启进程（会中断在途请求）。

### 三个域名行为不一致
- 检查 `nginx -T | grep -n 'server_name'`，`deploy/nginx/relay-cloud.conf` 是否被 certbot 覆盖（会出现只返回 404 的新 server 块）。
- 回装：`bash ops/install-config.sh && nginx -t && nginx -s reload`。

## 二、鉴权/账号

### 401 invalid_api_key
- key 是否带 `sk-`？库里存裸串；客户端必须带 `sk-`。
- 用户是否被禁用（`users.status=2`）→ 403。
- token 是否过期/额度耗尽。
- 刚建的 token 不在内存快照：等一次 Reload（管理端保存任意配置）或重启。

### 登录后立刻掉线
- 检查 `sessions` 表与服务器时间；Cookie 是 HttpOnly + Secure（只能 HTTPS）。
- 通过 Cloudflare 时确认 `X-Forwarded-Proto` 透传。

## 三、计费/额度

### 余额不扣 / 日志不出现
- 结算队列异步，等 1–2 秒。
- 进程刚重启，队列里有积压：看 `journalctl` 的 settle 日志。
- `logs.status=0` 的失败请求不扣费。

### 扣费偏高/偏低
- 确认 `token.group` 是否覆盖了用户分组（这是最常见的“为什么按 1.2 扣”）。
- `groups.ratio` 是否被改过；`models` 单价是否有人写错。
- 验证公式：`(prompt*input+completion*output+cache_read*cache_r+cache_write*cache_w)/1e6*ratio`。

### 毛利异常
- 跑 `python3 ops/rate-audit.py`，看是否有渠道 margin<0。
- 上游是否涨价（bingshan 面板的 key 分组 `rate_multiplier`）。
- 共用 key 的渠道成本别重复计（见 PRICING）。

## 四、发布/槽位

### 发布后旧槽位还在跑
- 历史 bug：`blue-green.sh` 没有 `--drain-only` 分支（2026-11-24 已修）。
- 检查 `/var/log/relay-cloud-deploy.log` 是否有 `ERROR: 找不到二进制：--drain-only`。
- 手工：`bash /mnt/data/relay/scripts/blue-green.sh --drain-only 3100 blue`（inflight=0 后自动停）。

### 发布后无法回滚
- 两个槽位版本被覆盖：从 `/mnt/data/relay/incoming/` 或 `bin/relay.pre-*` 找旧包重新发布。

## 五、数据/磁盘

### 磁盘涨得快
- `logs` 表（37 万+行）与 WAL、`incoming/`、旧二进制。
- `du -sh /mnt/data/relay/* /var/log/*`；`journalctl --vacuum-size=500M`。
- 备份保留 14 份，每份 128MB，约占 1.8GB。

### 数据库损坏
```bash
sqlite3 /mnt/data/relay/data/relay.db 'pragma integrity_check;'
```
- 先停两个槽位，保留现场，用最近备份恢复（见 OPS.md）。

## 六、前端

### 页面白屏 / 旧版本
- 构建时 dist 没更新：`bash ops/build.sh` 重发。
- 浏览器缓存：强刷；检查响应头是否带 hash 资源。

### 移动端布局
- 断点 768px；`useIsDesktop()`；safe-area 仅 PWA 生效（浏览器地址栏不会给 inset）。

## 七、注册与支付（2026-12-18 接入）

### 注册提示“请输入 6 位邮箱验证码 / 邮箱验证码不正确”
- 注册必须先在 `/login` 的注册页保持选中 6 位数字验证码；60 秒内只能发一次，10 分钟过期，错 5 次失效；重新获取会作废旧码。
- 登录不需要邮箱验证码；如果用户把“登录”当成“注册”，请确认切换到了注册页签。

### 收不到验证码邮件
- 50m：`journalctl -u relay-post -n 50`，若反复 “mail bridge temporarily unavailable”：检查 nginx `/_relay_mail/*` 白名单、`mail_token` 与 50m 凭据一致性、50m 出站到 `api.jiuling.cloud:443`。
- 服务端：`sqlite3 -readonly /mnt/data/relay/data/relay.db 'select email,created_at,used from email_codes order by id desc limit 5;'`；队列 `select * from mail_jobs;`。
- 检查垃圾邮件/发件域名 SPF/DKIM；发件人固定 `noreply@xn--x0r804d.xyz`。

### 支付成功但余额没到
- 让用户在 `/topup` 点“我已支付，查单”（调用 `POST /api/topup/check`，服务端验签查单并幂等入账）。
- 查库：`select id,user_id,cents,micros,status,trade_no,paid_at from topups where id=?;`
- 确认 `https://api.jiuling.cloud/api/payment/mapay/notify` 能在公网收到（nginx 日志）；检查 `state/mapay.json` 与 Harbor 商户一致。
- 不要手工 `update topups set status='paid'` 或直接加余额；真实退款走码支付后台人工处理并登记。

### 充值页显示“在线充值暂未开放”
- 检查 `/mnt/data/relay/state/mapay.json` 存在、600、JSON 合法（`pid` 数字、`secret` ≥16 位）；`options.payment.enabled` 不是 `false`。
- 修改后需让服务重新加载（蓝绿发布或 Reload），并通过登录后的 `/topup` 页面确认。
