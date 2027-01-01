# 架构

## 1. 请求链路

```
客户端
  │  HTTPS（api.jiuling.cloud 单一入口，证书独立）
  ▼
nginx :443
  │  proxy_pass http://relay_cloud_backend（keepalive 64，读超时 600s，关闭 buffering）
  │  当前槽位来自 snippets/relay-cloud-upstream.conf 的一行
  ▼
relay-cloud-green :3101（或 relay-cloud-blue :3100）
  │
  ├─ 鉴权：Bearer sk-xxx → snap.Tokens[key] → 用户/分组/额度/白名单
  ├─ 路由：models 表 + channels（分组、优先级、权重、熔断冷却）
  ├─ 适配：OpenAI Chat / Anthropic Messages / Responses / Images
  ├─ 转发：上游 HTTP（流式 SSE 逐块回写，first_token_ms 记录首字）
  └─ 结算：写 logs + 扣 tokens/users.used_quota/balance（批量事务）
  ▼
上游（bingshan / zhenghui / claudex …）
```

## 2. 运行形态

- 单二进制 `relay`，前端静态资源通过 `go:embed` 打进 `internal/webui/dist`。
- **蓝绿双槽位**：`relay-cloud-blue:3100`、`relay-cloud-green:3101` 共用同一个 SQLite 文件；同一时刻只有一个对外（nginx upstream 指向它），另一个在发布时启动做健康检查，切换后等旧槽位在途请求归零再停。
- 状态文件 `/mnt/data/relay/state/active` 记录当前对外槽位，与 nginx upstream 必须一致。
- SQLite 开 WAL；读多写少，写入走单事务批量结算队列（`internal/app/app.go` 的 Settle 批处理）。

## 3. 代码结构

| 路径 | 职责 |
|---|---|
| `cmd/relay` | 启动、参数（`--listen` / `--db` / `--log-json`） |
| `internal/app` | 进程级容器：快照加载/Reload、结算队列、余额/额度缓存 |
| `internal/store` | SQLite 访问层、迁移、查询 |
| `internal/api` | HTTP 控制面与数据面、鉴权中间件、SSE |
| `internal/adapters` | 上游协议适配（chat / messages / responses / images） |
| `internal/router` | 渠道选择、熔断/冷却 |
| `internal/billing` | 模型单价 × 分组倍率 × 用量 → µ$ |
| `internal/mapay` | 码支付经典协议客户端（表单签名、通知验签、主动查单） |
| `internal/api/email.go` | 注册邮箱验证码发送、`/_relay_mail/pull|ack` 邮件队列 |
| `internal/api/payment.go` | 在线充值下单、回调入账、查单、订单列表 |
| `internal/auth` | 密码哈希、会话、key 解析 |
| `internal/webui` | 前端 embed + 管理控制台路由 |
| `web/` | React 19 + TypeScript + Tailwind 4 + Vite（Bun 构建） |

## 4. 关键设计

### 快照与热更新
启动时把 users/tokens/channels/groups/models/options 全部读进内存快照（`Snapshot`），请求只读内存。管理端写接口保存后调用 `App.Reload()` 重建快照并 bump version；`/healthz` 的 `version` 字段可用于确认是否生效。

### 结算
请求结束（成功/失败/中断）生成 `store.LogRecord` 并入队，后台批量事务写 `logs` 并扣额度。因此日志可能比请求晚 1–2 秒出现。

### 分组与计费
- 请求分组：`token.group` 非空优先，否则 `user.group`。
- 倍率：`groups.ratio`；模型单价：`models.input_price/output_price/cache_read_price/cache_write_price`（USD / 1M tokens）。
- `cost` 单位 µ$，四舍五入到整数。
- 结果：同一模型在不同分组卖不同价，例如 `deepseek-flash` 在「DeepSeek 特价 0.1x」是 0.1 倍、在「DeepSeek 官key」是 0.6 倍；Claude 也有分组倍率差异。

### 流式健壮性（2026-12-15）
- **总时限 vs 排空**：上游总时限 `relay.upstream_timeout_seconds`（默认 900s），客户端断开后只用 `drain_seconds`（180s）排空；渠道空闲用 `timeout_seconds`（默认 180s，Kimi 600s）。
- **截断**：`CopySSEFilter` 只转发完整 SSE 行，没有换行的半截 JSON 直接丢弃；responses/chat 上游「无正文无 usage」先同渠道重试再换渠道；已经输出正文后被掐断时不伪造 `finish_reason`/`[DONE]`，让客户端识别为流中断并重试。
- **HTML 错误页**：上游 CDN 的 502/504 HTML 在对外文案里收敛成「上游返回 HTTP 504 错误页」（`internal/api/errmask.go`）。

### 邮箱注册验证（2026-12-18）
```
登录页注册 → POST /api/auth/email/send
   ├─ 校验 register.enabled、邮箱格式、未注册、60 秒间隔、每小时 5 次
   ├─ 生成 6 位验证码，email_codes 存 sha256(email:code)，mail_jobs 存待发任务
   └─ 返回 200（不返回验证码）
hkcn2-50m relay-post.service → 每 ~1s 拉 POST /_relay_mail/pull（仅邮局 IP + Bearer）
   ├─ GET 到 {ID,Email,Code,Purpose,Deadline} → 本机 Postfix 发信（固定模板）
   └─ POST /_relay_mail/ack 删除任务
提交注册 → POST /api/auth/register {username,password,email,code}
   ├─ 校验邮箱唯一、用户名唯一、密码强度、验证码（最新未使用、10 分钟内、错 5 次）
   └─ 事务：验证码置 used=1 + 插入 users → 建会话
```
登录 `POST /api/auth/login` 不变，只用用户名和密码。前端表单在 `web/src/pages/user/Login.tsx`。

### 码支付在线充值（2026-12-18）
```
/topup → GET /api/payment/info → 选金额/方式 → POST /api/payment/mapay/create
   ├─ 校验 payment.enabled、mapay.json、金额 1–200 元、当日累计 ≤ 500 元
   ├─ 插入 topups(status=pending, id=JL+32hex, micros=cents*10000)
   └─ 返回码支付 form action+fields → 浏览器 POST 到 pay.mapay.cn
支付完成
   ├─ 码支付异步通知 POST /api/payment/mapay/notify（验签；条件更新 status=paid + users.balance+=micros）
   └─ 浏览器回流 GET /api/payment/mapay/return → 302 /topup?order=<id>（不入账）
用户点「我已支付，查单」/ 返回页自动查 → POST /api/topup/check → client.Query → 同样幂等入账
```
通知与查单都调用 `settleTopup`：核对 `method/cents`，只有 `pending` 才更新并加余额；重复通知返回 success 不重复加钱。凭据 `/mnt/data/relay/state/mapay.json`（0600），商品名「啾灵 API 调用额度」。台账在 `topups` 表。

### 管理后台：上游余额 / zhenghui 充值
- 连通性页（`/admin/health`）调用 `GET /api/admin/upstream-balance` 并行查 bingshan / zhenghui / claudex，60 秒缓存。
- zhenghui 行「充值」调用 `/api/admin/upstream-recharge/options` 与 `/api/admin/upstream-recharge/order`；后端用 go-qrcode 生成二维码 data URL，订单 30 分钟有效。
- 实现：`internal/api/upstreambalance.go`、`internal/api/upstreamrecharge.go`，前端 `web/src/pages/admin/Health.tsx`。

### 前端
单页控制台，`/admin/*` 管理端，`/dashboard`、`/usage`、`/tokens` 用户端。桌面 ≥768px 与移动端两套布局；移动端有底部导航、safe-area、触摸反馈。

## 5. 部署拓扑

- nginx（系统包）→ 本机 relay 槽位（systemd）。
- 本副本 `api.jiuling.cloud` 为 DNS 直连源站，未使用 Cloudflare 代理。
- 证书：certbot（`/etc/letsencrypt/live/api.jiuling.cloud`，HTTP-01 webroot），续期只动证书不动 server 块。
- 上游出站走本机直连（香港到 bingshan 约 8ms）。

## 6. 与旧站的关系

旧 new-api 站（`38.55.x`，主站割接前）已于 2026-11-24 被本网关取代；历史日志已导入生产库 `logs`（37 万行）。旧站的利润看板脚本仍留在本机 `/opt/new-api-work`，仅作历史参考，**不在生产链路里**。
