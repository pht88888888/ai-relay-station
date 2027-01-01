# 自研中转站 · 设计文档

> 目标：完整替代 `new-api`，2026-11 起自用。开发在 `/opt/relay`，运行在 `<BUILD_IP>`（香港）。
> 本文是唯一事实来源；改设计先改这里。

## 一、为什么重写

new-api 能跑，但有四个结构性问题直接影响用户体验和交付速度：

1. **热路径写库**：每个请求同步写 `logs` 表（SQLite），并发一高就排队。
2. **解析响应流**：为了算 token，把每条 SSE `data:` 拆开重新反序列化，CPU 和延迟都白花。
3. **计费口径绕**：`quota / 500000`、`ModelRatio = 价格/2`、`GroupRatio`、`tiered_expr`
   四层套娃，改一次价格要算半天，还出过一次非流式 usage 丢失的计费事故。
4. **定制补丁与上游耦合**：thinking 过滤、system role 改名、reasoning_effort 默认、int/float
   容错、usage 解析修复，五个补丁散在框架里，升级就冲突。

新架构对应地做四件事：异步批量落库、字节级透传、单一价格表、补丁内建。

## 二、技术选型

| 项 | 选择 | 理由 |
|---|---|---|
| 语言 | Go 1.26 | SSE 透传仅需几十字节/请求；单核数千并发；交叉编译单文件 |
| 存储 | SQLite（WAL）+ `modernc.org/sqlite` | 纯 Go 无 cgo，便于交叉编译；单机规模够用 |
| 路由 | 标准库 `net/http` ServeMux（1.22+ 方法+路径模式） | 不引框架 |
| 前端 | React + TS + Vite + Tailwind，`go:embed` 进二进制 | 与现有栈一致，单文件部署 |
| TLS | nginx 反代（保留） | 证书续期、gzip、限流交给 nginx，业务进程不碰 TLS |

依赖只有两个：`modernc.org/sqlite`、`golang.org/x/crypto`（argon2）。

## 三、计费口径（重写，必须看）

**内部一律用微美元整数 `µ$`（1 µ$ = 0.000001 USD）。**

```
单次请求成本 = round( (输入 + 权重×输出 + 缓存读 + 缓存写) × 分组倍率 )
其中每类 token 的贡献 = tokens × 该模型该类价格($/M)
```

因为 `tokens × ($/M)` 的量纲正好是微美元：

```
1 token × $2/M = 2 µ$        （$2/M × 1e6 tokens = $2 = 2e6 µ$）
```

所以价格表就直接填**上游官方 $/M 原价**，不再有 `ModelRatio = 价格/2` 这种换算。

| 概念 | 定义 |
|---|---|
| 模型价格 | `models` 表，字段是 `$/M` 原价；分档时按 `len` 选区间 |
| 分组倍率 | `groups.ratio`；售价 = 原价 × ratio |
| 图片/按次 | `models.per_request_price`（USD/张）→ `× 1e6` |
| 用户余额 | `users.balance`，µ$ |

**与 new-api 的换算**：`旧 quota × 2 = µ$`（因为 500000 quota = $1 = 1e6 µ$）。迁移无损。

⚠️ 分档（长上下文加价）：`models.tiers` 存 JSON 数组，按 `len` 升序匹配第一个满足
`min < len <= max` 的档位，用该档的单价；不配则用顶层单价。**不再用表达式字符串**，
避免算错和注入。

## 四、数据模型

见 `internal/store/schema.sql`。要点：

- `tokens.key` 存 48 位裸 key，客户端拿 `sk-<key>`；迁移时保留原值，**客户不用换 key**。
- `users.password` 存 argon2id PHC 串（`m=19456,t=2,p=1`），与 new-api 完全一致，
  迁移后老密码直接能用。
- `channels.group` 是逗号分隔的分组名列表，一个渠道可服务多个分组。
- `logs` 只写成功/失败的结算记录，异步批量插入。

## 五、热路径设计

```
请求 → nginx → 鉴权(内存) → 选渠道(内存) → 透传上游 → 流式回写 → 结算(异步)
```

### 鉴权
令牌、用户余额、分组、渠道、价格全部常驻内存（`app.Snapshot`，`atomic.Pointer` 整体替换）。
后台改配置后 bump 一个版本号，各进程 5 秒内重新加载；管理端动作立即触发重载。

### 透传
上游响应体**按字节搬运**，不反序列化。只在末尾的 `usage` 块和 `[DONE]` 上做一次轻量扫描
（对 `data:` 行做前缀匹配 + 只解析含 `"usage"` 的行），流式场景 CPU 接近零。

### 结算
请求结束时把结算记录塞进有缓冲 channel（8192），后台协程每 100ms 或攒满 500 条批量写一事务：
`INSERT logs` + `UPDATE tokens.used_quota` + `UPDATE users.balance`。
进程退出时 flush。余额扣减同时写内存快照（`atomic` CAS），保证并发下准确。

## 六、API 契约

### 数据面
| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/v1/chat/completions` | OpenAI 兼容，流式/非流式 |
| POST | `/v1/responses` | OpenAI Responses API（DSH 用） |
| POST | `/v1/messages` | Anthropic Messages API（Claude Code 用） |
| POST | `/v1/images/generations` | 生图，按张计费 |
| GET | `/v1/models` | 当前令牌可用模型 |
| GET | `/user/balance`、`/v1/user/balance` | DeepSeek 兼容余额 |
| GET | `/v1/dashboard/billing/subscription|usage` | 老客户端兼容 |

鉴权：`Authorization: Bearer sk-xxx`，或 `/v1/messages` 的 `x-api-key: sk-xxx`。

### 控制面（`/api/*`，会话 cookie 或 Bearer 用户令牌）
用户：`/api/auth/register|login|logout`、`/api/user/self`、`/api/token/*`、`/api/log/*`、
`/api/redeem`、`/api/balance`。
管理：`/api/admin/{channels,models,users,redemptions,logs,groups,options}`。

## 七、渠道路由

`abilities` 由渠道实时派生，不落表。选路规则：

1. 过滤 `status=1` 且模型在 `models` 列表内、分组匹配的渠道
2. 按 `priority` 降序，取最高优先级的一批
3. 组内按 `weight` 加权随机
4. 失败（5xx / 超时 / 连接错误）→ 同批下一个渠道重试，最多 `RETRY_MAX` 次
5. 渠道失败累加计数，达到阈值进入 60 秒冷却（熔断），冷却期内不参与选路
6. **流式已开始输出后不再重试**（避免重复计费和重复内容）

## 八、适配层

上游全部是 OpenAI 兼容协议，所以内部统一转成 OpenAI Chat 格式调用：

| 入站 | 处理 |
|---|---|
| `/v1/chat/completions` | 直通（只补 `reasoning_effort` 等默认值） |
| `/v1/messages` | Anthropic → OpenAI 请求转换；响应 OpenAI → Anthropic（含流式事件序列） |
| `/v1/responses` | Responses → OpenAI 请求转换；响应反向转换 |

内建的「补丁」（对应 new-api 那五个）：
- `<thinking>` 标签过滤（按渠道开关）
- `system` role 改名为 `system_setting`（按渠道列表，且检测到工具上下文时保持原 role）
- `reasoning_effort` 缺失时补默认值（按渠道列表）
- 上游数字写成浮点（`43.0`）的容错解码
- usage 解析：流式取末块，非流式读 `usage` 字段，缺失才回退估算

## 九、数据迁移（从 new-api）

| 源 | 目标 | 映射 |
|---|---|---|
| `users` | `users` | `quota × 2 = balance`；`used_quota × 2 = used_balance`；密码原样保留 |
| `tokens` | `tokens` | `remain_quota × 2`、`used_quota × 2`；key 原样；`unlimited_quota` → `unlimited` |
| `channels` | `channels` | `models`/`group` 逗号串原样；`setting` 保留 proxy/h2 配置 |
| `options.GroupRatio` | `groups.ratio` | JSON 解析 |
| `options.ModelPrice` | `models.per_request_price` | 直接是 USD |
| 价格表达式 | `models.input/output_price` | 从 `billing_expr` 反推 $/M |
| `redemptions` | `redemptions` | `quota × 2`，`used_user_id` 原样 |

迁移脚本 `scripts/migrate-from-newapi.py`：只读源库，输出新库 + 一份对账报告
（用户数、令牌数、余额合计、渠道数、价格表覆盖率），余额合计必须逐笔对得上。

## 十、部署

```
/opt/relay/bin/relay            二进制
/opt/relay/data/relay.db        数据库
/etc/systemd/system/relay.service
/etc/nginx/conf.d/api.conf      反代（沿用现有配置，换 upstream 端口）
```

蓝绿：`relay` 支持 `--listen :3000/:3001`，部署脚本换端口 + nginx reload，与现有
`ops/zero-downtime-deploy.sh` 同思路。

## 十一、验收标准

- [ ] 全部 6 个数据面端点行为与现有站一致（用真上游、真令牌逐条对比）
- [ ] 流式首字延迟不高于现有站，且省掉代理跳转后应有明显下降
- [ ] 计费与现有站逐笔对得上（同一请求两边算出的价格差 < 0.5%）
- [ ] 断流、上游 5xx、超时、并发 50 下不丢结算、不重复计费
- [ ] 迁移后所有老令牌（sk-）开箱可用，老密码可登录，余额分毫不差
- [ ] 管理端能改渠道/价格并 5 秒内生效，无需重启
