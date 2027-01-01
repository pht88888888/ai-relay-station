# Relay 控制面 API 契约

Base：同源（`/api/...`）。认证：HttpOnly Cookie `relay_session`（登录后自动带上）。
所有响应为 JSON。错误统一形状：

```json
{"error": {"type": "invalid_request_error", "message": "人类可读的中文提示"}}
```

金额一律用 **µ$（微美元，整数，1 USD = 1,000,000 µ$）**；
同时提供 `*_usd` 的浮点字段方便展示（保留 6 位小数、展示时按需四舍五入到 2–4 位）。

---

## 1. 认证

### POST /api/auth/login
```json
// 请求
{"username":"demo01","password":"demo12345"}
// 200
{"user": User}
```
失败：401 `用户名或密码错误`；403 `账号已被禁用`。

### POST /api/auth/register
```json
// 请求
{"username":"demo01","password":"demo12345","email":"a@b.com"}
// 200
{"user": User}
```
用户名 3–32 字符，密码 ≥8 字符。失败：403 `本站暂未开放注册`，409 `用户名已存在`。

### POST /api/auth/logout
`{}` → `{"ok":true}`

---

## 2. 数据结构

### User
```json
{
  "id": 2, "username": "demo01", "display_name": "demo01", "email": "a@b.com",
  "role": 1, "status": 1, "is_admin": false,
  "balance": 4999321, "balance_usd": 4.999321, "used_balance": 679,
  "group": "test", "aff_code": "5SPN",
  "created_at": 1795429763
}
```
`role`: 1=普通用户，10=管理员。`status`: 1=正常，2=禁用。

### Token
```json
{
  "id": 2, "name": "我的key",
  "key": "sk-7AtpxYiz...",        // 完整 key，仅创建时下发
  "masked": "sk-7AtpxY****DJfu",
  "status": 1, "quota": 0, "remain": -1, "used_quota": 0, "unlimited": true,
  "group": "", "model_limits": "", "allow_ips": "",
  "expires_at": 0, "created_at": 1795429763, "last_used_at": 0
}
```
`quota`/`remain`/`used_quota` 单位 µ$；`unlimited=true` 时 `remain=-1`；`expires_at=0` 表示永不过期。

### Log
```json
{
  "id": 12, "request_id": "b5279d...", "user_id": 1, "username": "tester",
  "token_id": 1, "token_name": "t1", "channel_id": 1, "channel_name": "DS组22",
  "model": "deepseek-v4.1-flash",
  "prompt_tokens": 35, "completion_tokens": 46,
  "cost": 78, "cost_usd": 0.000078,
  "is_stream": 1, "first_token_ms": 2959, "duration_ms": 3149,
  "status": 1, "error": "", "created_at": 1795429431
}
```
`status`: 1=成功，0=失败。

---

## 3. 用户接口（需登录）

### GET /api/user/self
→ `{"user": User}`

### GET /api/user/dashboard
```json
{"balance":4999321,"balance_usd":4.999321,"today_requests":12,"today_cost":340,
 "today_usd":0.00034,"total_requests":98,"token_count":3,"used_balance":679}
```

### GET /api/group/list
```json
{"data":[{"name":"default","display_name":"默认分组","ratio":1.0}]}
```

### GET /api/models
可用模型列表：`{"data":[{"id":"deepseek-v4.1-flash","object":"model","created":1700000000,"owned_by":"relay"}]}`

### GET /api/token/list
→ `{"data":[Token, ...]}`

### POST /api/token/create
```json
{"name":"我的key","quota":0,"unlimited":true,"group":"","model_limits":"","expires_at":0}
```
→ `{"token": Token}`

### POST /api/token/update
```json
{"id":2,"name":"改名","status":1,"quota":1000000,"unlimited":false,"group":"","model_limits":"","expires_at":0}
```
→ `{"ok":true}`

### POST /api/token/delete
`{"id":2}` → `{"ok":true}`

### GET /api/log/list?page=1&size=20&model=&token_id=&start=
```json
{"data":[Log,...],"total":98,"page":1,"size":20}
```

### POST /api/redeem
`{"key":"ad709ac6..."}` → `{"ok":true,"amount":20000000,"amount_usd":20,"balance":...,"balance_usd":...}`
失败：404 `兑换码不存在`，409 `该兑换码已被使用`/`该兑换码已失效`/`该兑换码已过期`。

### GET /api/user/balance（数据面，Bearer key）
DeepSeek 兼容余额查询，见 DESIGN.md。

---

## 4. 管理员接口（需 role=10）

### GET /api/admin/channels
```json
{"data":[{"id":1,"name":"DS组22","type":"openai","base_url":"https://bingshan.xyz",
  "api_key":"sk-1****abcd","models":"deepseek-v4.1-flash","group":"test",
  "priority":100,"weight":1,"status":1,"setting":"{}","created_at":123}]}
```

### POST /api/admin/channel/save
```json
{"id":0,"name":"新渠道","type":"openai","base_url":"https://...","api_key":"sk-xxx",
 "models":"a,b,c","group":"test","priority":100,"weight":1,"status":1,
 "setting":"{\"proxy\":\"socks5://127.0.0.1:1080\"}"}
```
`id=0` 新建。`api_key` 传回带 `****` 的掩码表示不修改。
`setting` 是 JSON 字符串，支持键：`proxy`、`http2_connection_shards`、`protocol`（`responses` 走上游 Responses）、
`timeout_seconds`（流空闲）、`first_content_timeout_seconds`（有头无正文保护）、`max_images`（单请求最多图，
0=不限）、`disable_thinking_filter`、`system_role_alias`、`reasoning_effort_default`。

### POST /api/admin/channel/delete
`{"id":1}` → `{"ok":true}`

### GET /api/admin/models
```json
{"data":[{"name":"deepseek-v4.1-flash","display_name":"","input_price":0.45,
  "output_price":1.35,"cache_read_price":0.045,"cache_write_price":0.45,
  "per_request_price":0,"tiers":"","enabled":1}]}
```
价格单位 **USD / 1M tokens**；`per_request_price` 是每次请求的美元单价（图片模型用）。

### POST /api/admin/model/save
同结构（含 `name`），upsert。

### POST /api/admin/model/delete
`{"name":"xxx"}`

### GET /api/admin/users?q=关键字
```json
{"data":[{"id":2,"username":"demo01","display_name":"demo01","email":"",
  "role":1,"status":1,"balance":0,"balance_usd":0,"used_balance":0,"used_usd":0,
  "group":"test","request_count":0,"created_at":0,"last_login_at":0}]}
```

### POST /api/admin/user/save
新建（`id=0`，必填 `username`/`password`）或修改：
```json
{"id":2,"password":"","group":"test","status":1,"role":1,
 "balance":1000000,"add_balance":500000}
```
`balance`（绝对值 µ$）与 `add_balance`（增量 µ$）二选一，`null` 表示不改。

### GET /api/admin/redemptions
```json
{"data":[{"id":382,"key":"ad709ac6...","amount":20000000,"amount_usd":20,
  "status":3,"used_by":133,"expires_at":0,"created_at":0,"redeemed_at":0}]}
```
`status`: 1=可用，2=禁用，3=已用。

### POST /api/admin/redeem/create
```json
{"amount_usd":20,"count":10,"expires_at":0,"name":"双十一"}
```
→ `{"keys":["....",...],"amount":20000000}`

### GET /api/admin/options
→ `{"data":{"register.enabled":"true","default.group":"","relay.max_retry":"2", ...}}`

### POST /api/admin/option/save
```json
{"register.enabled":"true","default.group":"default"}
```
→ `{"ok":true}`（key 为完整选项名，value 为字符串）

流相关选项：`relay.upstream_timeout_seconds`（请求总时限，默认 900）、`relay.drain_seconds`（客户端断开后的排空，默认 180）、
`relay.stream_idle_seconds`（流空闲，默认 180）、`relay.first_byte_timeout_seconds`（默认 30）、
`relay.first_content_timeout_seconds`（默认 0=关闭）。详见 `docs/OPS.md`。

### GET /api/admin/upstream-balance?refresh=1
并行查询上游账号余额，60 秒缓存；`refresh=1` 强制刷新。仅管理员。

```json
{"data":[{"name":"bingshan","base":"https://bingshan.xyz","balance":55.02,"updated_at":1797302084},
         {"name":"zhenghui","base":"https://zhenghui.bond","balance":52.72,"updated_at":1797302084},
         {"name":"claudex","base":"https://claudex.org","balance":7.30,"updated_at":1797302084}],"cached":true}
```

### GET /api/admin/upstream-recharge/options?provider=zhenghui|bingshan_vip
读取对应上游（zhenghui 或 Bingshan VIP）的支付方式、上下限与手续费（给后台「充值」弹窗用）。

```json
{"data":{"methods":[{"type":"alipay","label":"支付宝","currency":"CNY"},
                    {"type":"wxpay","label":"微信支付","currency":"CNY"}],
         "min_amount":1,"max_amount":100000,"fee_rate":1.5,"order_timeout_minutes":30}}
```

### POST /api/admin/upstream-recharge/order
给 zhenghui 创建待支付充值订单（只下单、不扣款；30 分钟内有效）。

```json
{"amount":10,"payment_type":"alipay","provider":"zhenghui"}
```
`provider` 可为 `zhenghui`（默认）或 `bingshan_vip`。→
```json
{"data":{"order_id":123,"amount":10,"pay_amount":10.15,"fee_rate":1.5,"status":"PENDING",
  "payment_type":"alipay","out_trade_no":"ord_...","payment_mode":"qrcode",
  "expires_at":"2026-12-15T12:00:00+08:00",
  "qr_text":"https://...","qr_image":"data:image/png;base64,...","pay_url":"https://...",
  "provider":"zhenghui","resume_token":"..."}}
```
`amount` 为 USD，范围 1–100000；`payment_type` 只支持 `alipay` / `wxpay`（`payment_type=easypay|epusdt` 在下单接口会 503）。

### GET /api/admin/logs?page=&size=&model=&token_id=&start=
同 `/api/log/list`，但可看全部用户。

---

## 5. 前端页面建议

| 路由 | 页面 | 关键内容 |
|---|---|---|
| `/login` | 登录 / 注册 | 单卡片，页签切换 |
| `/` | 仪表盘 | 余额大数字、今日请求/消费、近 7 日折线、快捷「新建令牌」「兑换」 |
| `/tokens` | 令牌 | 表格 + 新建弹窗；新 key 创建后**必须**一次性完整展示并支持复制 |
| `/usage` | 用量明细 | 带筛选的日志表 + 分页；要能看到模型、token 数、费用、耗时、状态 |
| `/topup` | 充值 | 兑换码输入框，成功后余额数字带动画 |
| `/admin/channels` | 渠道管理 | 表格 + 抽屉编辑 |
| `/admin/models` | 模型定价 | 表格内联编辑 |
| `/admin/users` | 用户管理 | 搜索 + 改余额/分组/封禁 |
| `/admin/redemptions` | 兑换码 | 批量生成，生成后展示可复制列表 |
| `/admin/logs` | 全站日志 | 同用量明细，无用户过滤 |

交互要求（用户明确要求，按「成熟产品」标准交付）：
- 所有可点击元素有 hover / active / focus 态与过渡动画（150–250ms ease-out）
- 所有异步操作有 loading 态；按钮提交中禁用并显示 spinner
- 表格 loading 用骨架屏，不要白屏
- 长任务（批量生成兑换码、导出）要有进度反馈
- 错误用 toast 展示，不用 alert
- 移动端可用（≥ 375px）
