# 上游与账单

## 1. 账号总览

密码在 **`/root/.upstream-creds.json`（600）**，报表脚本自动读取；不要复制进仓库。

| 上游 | 面板 | 账号 | 用途 |
|---|---|---|---|
| bingshan（旧主站，已停用） | https://bingshan.xyz | `jiuling@agent.com` | 渠道已全部删除；凭据归档 `/root/.upstream-creds-old-bingshan.json`，仅保留接口参考 |
| bingshan_vip（BS VIP） | https://nb.vip.bingshan.xyz | `<QQ>@qq.com` | 2026-12-15 新开的独立隔离实例；当前承载 GPT/DeepSeek/GLM/Gemini 等主力渠道 |
| niucodes | https://niucodes.com | `jiuling`（sub2api） | GPT + Gemini |
| claudecodes | https://claudecodes.org | 同 niucodes 账号（user id 3124） | Claude/GPT（同一账号，不同 key） |
| claudex | https://claudex.org | `pht88888888@qq.com` | Gemini 图片/低价 gemini |
| zhenghui | https://zhenghui.bond | `jiuling@jiuling.com` | DeepSeek 0.05 / DeepSeek 官key / Grok；管理后台可直接充值 |

**注意**：niucodes 与 claudecodes 是同一 sub2api 账号（id 3124），余额是同一个，核对余额时不要相加；两个站的 key 各自独立计费。

## 2. 余额/账单接口

### bingshan / claudex（sub2api 系，注意不是 new-api 的路径）
- 登录：`POST {base}/api/v1/auth/login`，JSON `{"username": <email>, "email": <email>, "password": ...}`
  → `data.access_token`（JWT，后续 `Authorization: Bearer`）
- 余额：`GET /api/v1/auth/me`
- key 列表：`GET /api/v1/keys?page_size=100` → `items[]`（`id`、`key`、`name`、`group_id`、`status`）
  - **不返回分组倍率**，`group_id` 需要到面板看；接口里没有 groups 端点
- 用量：`GET /api/v1/usage/stats?start_date=YYYY-MM-DD&end_date=YYYY-MM-DD&timezone=Asia/Shanghai&api_key_id=<id>`
  → `total_actual_cost`（USD）
  - **`model=` 参数会被忽略**，只能按 key 汇总
- 对账：`total_actual_cost` 与 `models` 表基准价×token 的比值即当日有效倍率

### bingshan_vip（BS VIP 独立实例，2026-12-15 接入；当前唯一在用的 bingshan 账号）
- 域名：`https://nb.vip.bingshan.xyz`（独立 sub2api 实例，账号 user_id=3，2026-12-15 13:56 创建；余额/keys 与旧 `bingshan.xyz` 账号不共享）。
- **没有 `/ext/jiuling/v1`**，只走 `/api/v1/*`：
  - 登录：`POST /api/v1/auth/login`（email/password）→ `data.access_token`
  - 余额：`GET /api/v1/auth/me` → `data.balance`
  - 分组：`GET /api/v1/groups/available`（重点组当前费率：22=0.05、24=0.055、30=0.11、37=0.14、11=0.5、17=0.35、33=0.14、47=0.45、29=1）
  - key：`GET /api/v1/keys?page_size=100`（只有 `key_prefix`，按渠道 key 前 8 位对）；创建 `POST /api/v1/keys` 支持 `custom_key`
  - 用量/账单：`GET /api/v1/usage/stats?...&api_key_id=<id>` → `total_actual_cost`；逐条明细 `GET /api/v1/usage?start_date=&end_date=&page=&page_size=&api_key_id=` 有 `input_cost/output_cost/cache_read_cost/rate_multiplier`
- 该实例缺少组 18（Kimi）；组 25/44/45/61 等也不在可用组里。
- 支付/充值接口与 zhenghui 同构：`/api/v1/payment/config`、`/checkout-info`、`POST /api/v1/payment/orders`（`payment_type=alipay|wxpay`，`order_type=balance`，`payment_source=hosted_redirect`，`return_url=<base>/payment/result`）、`POST /api/v1/payment/orders/{id}/cancel`；支付宝返回 `qr_code=https://qr.alipay.com/...`，微信返回 `qr_code=wxp://...` + `pay_url=https://mzf.net.cn/...`。
- 余额：2026-12-15 14:42 已充值 $100；**可充值**：`/api/v1/payment/config` enabled=true，`checkout-info` 提供 alipay/wxpay，最低 $1、手续费 0%、订单 30 分钟有效；管理后台「Bingshan VIP」行已支持生成支付二维码/链接（2026-12-15 实测下单+取消成功）。
- 当前渠道接入：VIP 渠道 **72/73/74/75/76/77**（`BingshanVIP·...`，priority 10）分别承载组 24/30/22/17/37/47。旧主站渠道 9/14/24/49/59/61（2026-12-15 15:1x）与最后渠道 57 GPT Image（17:0x）均已删除，旧 `bingshan.xyz` 不再有渠道；旧站账号余额约 $19.20 未使用。2026-12-15 删除的渠道：11 Claude（新旧站上游均报 `unknown provider`）、50 Kimi（上游 GROUP_DISABLED、VIP 无组18）、51 Grok（旧站 502）、58 Nano Banana（claudex 超时/524）、以及原本停用的 15/44/60；11/58 等渠道行备份在 `/root/.deleted-channels-20261215.json`（15/44/60 见 DB 备份 `relay-20261215-145406.db.gz`）。key 映射见 `/root/.upstream-vip-keys.json`。
- `ops/profit-report.py` 已支持 `bingshan_vip`（provider 识别、key_prefix 对 key、/api/v1 usage 账单）。

### niucodes / claudecodes（sub2api，账号 id 3124）
- 登录：`POST {base}/api/user/login` → `data.access_token`
- 余额：`GET /api/user/self` → `quota`，USD = `quota / 500000`
- 当日用量：`GET /api/log/self/stat?type=2&start_timestamp=<unix>` → `quota`，USD = `quota / 500000`
- 明细：`GET /api/log/token?p=1&page_size=1000`
  - **分页有 bug**：`p` 无效，每页都返回第一页 → 不能翻页累加，只能取一页做抽样
  - 字段：`model_name`、`quota`、`prompt_tokens`、`completion_tokens`、`created_at`（秒）
- 两个站是同一账号，余额/用量是同一份，**成本只算一次**

### zhenghui（sub2api，DeepSeek / Grok）
- 登录：`POST {base}/api/v1/auth/login`，JSON `{"email": <email>, "password": ...}` → `data.access_token`
- 余额：`GET /api/v1/auth/me` → `data.balance`
- 分组/倍率：`GET /api/v1/groups/available` → `id`、`name`、`rate_multiplier`、`peak_rate_enabled`
  - 99 DeepSeek 官key `0.36`；213 `deepseek特殊渠道0.05倍率` `0.05`；
    229 `DeepSeek特殊渠道官key【不支持新模型】 0.2x`，我方账号专属实际 `0.05`；25 Grok Ultra `0.17`
- key 列表：`GET /api/v1/keys` → `data.items[]`（`id`、`name`、`key_prefix`、`group_id`，**不返回明文 key**）
- 用量：`GET /api/v1/usage/stats?start_date=YYYY-MM-DD&end_date=YYYY-MM-DD&timezone=Asia/Shanghai&api_key_id=<id>` → `total_actual_cost`
- 支付/充值（管理后台已封装）：
  - `GET /api/v1/payment/config`（min 1 / max 100000 USD、手续费 1.5%、订单 30 分钟有效）
  - `GET /api/v1/payment/checkout-info`（`methods` 只有 `alipay`、`wxpay`）
  - `POST /api/v1/payment/orders`，请求：
    ```json
    {"amount": 10, "payment_type": "alipay", "order_type": "balance", "is_mobile": false,
     "payment_source": "hosted_redirect", "return_url": "https://zhenghui.bond/payment/result"}
    ```
    → `data.order_id`、`amount`、`pay_amount`（含手续费）、`fee_rate`、`qr_code`（支付宝）/ `pay_url`（微信）、`expires_at`
  - 取消：`POST /api/v1/payment/orders/{id}/cancel`，body `{}`
  - 直接传 `payment_type=easypay|epusdt|stripe` 会 `503 method_not_configured`；`easypay` 在 checkout-info 里拆成 `alipay` / `wxpay`
  - 下单只创建待支付订单、不扣款；支付成功后 zhenghui 余额才会增加

### 管理后台的上游余额与充值接口
- `GET /api/admin/upstream-balance?refresh=1`：并行查 bingshan（`/ext/jiuling/v1`）/ zhenghui / claudex 余额，60 秒缓存；仅管理员。
- `GET /api/admin/upstream-recharge/options`：返回 zhenghui 的支付方式、上下限、手续费。
- `POST /api/admin/upstream-recharge/order`：请求 `{"amount": 10, "payment_type": "alipay"}`，返回含 `qr_image`（服务端生成的 PNG data URL）与 `qr_text` 的订单。
- 后台入口：管理后台 → 连通性 → 上游余额（zhenghui 行有「充值」）。凭据在 `/root/.upstream-creds.json` 的 `zhenghui` 条目。

## 3. 渠道 ↔ 上游 key 映射（2026-12-15 更新；2026-12-19 补充 DS 官key切换）

| 我方渠道 | 上游 | 备注 |
|---|---|---|
| 72, 73, 74, 75, 76, 77 | bingshan_vip | 组 24 / 30 / 22 / 17 / 37 / 47；2026-12-19 12:15 全部停用（75/77 迁移旧主站） |
| 9, 14, 15, 24, 59 | bingshan（旧主站） | GPT-Plus/Pro/FAST、一折 DS、DS 官key；15 于 2026-12-19 10:06 起承载 0.6 组 |
| 45, 47 | claudex | Gemini 4 / Grok Heavy（组44）；58 Nano Banana 已删除 |
| 66 | zhenghui 组213 | 上游 key id 78009；DeepSeek 0.05，一折组备用 |
| 69 | zhenghui 组25 | 上游 key id 78251；Grok Ultra 主渠道 |
| 70 | zhenghui 组99 | 上游 key id 79164；DeepSeek 官key 0.36；2026-12-20 12:10–12:28 为 0.6 官key组唯一渠道，12:28 起停用留备份；实测 `/v1/models` 为空、所有模型 503 |
| 95 | zhenghui 组279 | 上游 key `jiuling-cloud-ds-temp-official-20261220`（key id 83207）；临时官key 0.2x；2026-12-20 12:28–2026-12-21 10:42 为 0.6 官key组唯一启用渠道，现停用备份；可用 1017/1214/v4-pro，`deepseek-flash`/`deepseek-v4.1-flash` 映射到 1214，tools/ocr/asr/tts 不提供 |
| 71 | zhenghui 组229 | 上游 key id 79639；DeepSeek 0.05 全谷（1017），一折组主渠道 |
| 91 | zhenghui 组229 | 2026-12-19 11:18 起福利组主渠道；0.05，两个模型名映射 1017 |
| 92 | zhenghui 组276 | 2026-12-19 11:32 起 DeepSeek 新模低价 0.2x；1214 Flash + 0813 Pro |
| 93 | bingshan（旧主站）组29 | GPT Image；2026-12-19 12:15 起替代 VIP 90 |
| 94 | zhenghui 组72 | Gemini-ultra 0.85；2026-12-19 16:31 起 Gemini 4 主渠道 |
| 11 / 44 / 50 / 51 / 58 / 60 | 已删除 | Claude / GPT Image / Kimi / Grok / Nano Banana / DS组43（不可用或已停用） |
| 其余 | — | 以 `channels` 表 api_key 反查（上游 `/api/v1/keys` 的 `key_prefix` 可用来对 id） |

> zhenghui 的 key 只按前缀展示，实际 key 只在 `channels.api_key`；改 key 后上表的 key id 要重新核对。

核对方法见 `ops/rate-audit.py`（会打印每个渠道的上游 key id、分组名、实时倍率、我方倍率与毛利）。

## 4. 上游分组与倍率（bingshan / zhenghui 实时）

| 上游分组 | rate_multiplier | 我方对应 |
|---|---:|---|
| Zhenghui 组213（DeepSeek 0.05） | 0.05 | 4 个 DeepSeek 模型，**协议全家桶**：`/v1/chat/completions`、`/v1/responses`、`/v1/messages` 都能走，费率同为 0.05（2026-12-13 账单实测）；**官方峰谷：谷 1/4/0.02，峰 2/8/0.04**；渠道 66，一折组备用 |
| Zhenghui 组229（DeepSeek 特殊官key，标称 0.2x） | **0.05（账号专属 override，实测）** | 渠道 71，一折组主渠道；仅 `deepseek-v4.1-flash-1017`；**输入/输出全谷 1/4，但缓存读始终 0.04（是官方/组213/99 的 2 倍）**；不支持新模型 |
| Zhenghui 组99（DeepSeek 官key） | 0.36 | 渠道 70，2026-12-20 12:28 起停用备份（0.6 官key组改由组279 临时官key 渠道 95 承载）；2026-12-21 上游仍 403「分组已停用」；DeepSeek 全系 + tools；**和官方一样峰谷计费：谷 1/4/0.02，峰 2/8/0.04**（per-request 账单实测） |
| Zhenghui 组279（临时官key 0.2x） | 0.20 | 渠道 95，2026-12-20 12:28–2026-12-21 10:42 承载 0.6 官key组，现停用备份；上游 `/v1/models` 为 1017/1214/v4-pro 三个原生模型；`deepseek-flash`、`deepseek-v4.1-flash` 由我方映射到 1214；不提供 tools/ocr/asr/tts |
| Zhenghui 组25（Grok Ultra） | 0.17 | 渠道 69（Grok 主） |
| ⚡️Claude Max 【满智商】 | 0.55（公开）/ **0.75（我方 user_rate，实测按 0.75 扣）** | 渠道 11（已删除），我方 1.2；上游仅 opus-5 / opus-5-5 / sonnet-5 / sonnet-5-5 有号 |
| Claude-Max【满血·低价速蹬】（组 142） | **0.35（无账号 override）** | 渠道 98，我方 **0.5×官价**；平台 anthropic，仅 `claude-opus-5-5`/`claude-opus-5.5` 两个别名；**只能走 `/v1/messages`**，`/v1/chat/completions` 返回 400 PROTOCOL_MISMATCH（2026-12-21 实测） |
| DeepSeek 官key（组 2） | **0.36（账号专属；公开 0.40）** | 渠道 15，2026-12-21 10:42 起重新承载 0.6 组（priority 50），只开放四个实测可用 Flash 模型（flash/v4.1-flash/1017/1214）；上游组 2 当前无 Pro、无 tools；渠道模型列表已裁掉不可用项 |
| DS 组 22（DeepSeek【非官】，谷峰计费） | 公开 0.089 / **账号实际 0.055**（2026-12-25 `/ext/jiuling/v1/groups/rates` 实测） | 渠道 24（0.1x 备用，仍停用）、渠道 102（0.2x 兜底，priority 45）；**2026-12-25 实测上游有 `deepseek-v4.1-flash-1214` 和 `deepseek-v4-pro`，直连均 200**；0.2x 的 `deepseek-v4-pro-0813` 映射到 `deepseek-v4-pro`；非官组，1214 真实性未复测 |
| GPT 官key（组 21） | 0.21 | ~~渠道 10~~ **已下线**（上游置 inactive，2026-11-27 删渠道） |
| GPT FAST（组 37） | 0.15 | 渠道 59，我方 0.3（2026-11-27 接入） |
| GPT-Plus / Pro | 0.06 / 0.12 | 渠道 9 / 14，我方 0.12 / 0.2 |
| GLM / Kimi | 0.35 | 渠道 49/50，我方 0.6 |
| 🌟 Gemini-Ultra 反重力（组 47） | 0.45（按 token） | 渠道 61，我方 0.8×官价（2026-12-10） |
| Grok Ultra | 0.15（bingshan 组33，12-12 23:00 起 502）/ 0.17（Zhenghui 组25）/ 0.20（Claudex Grok Heavy 组44） | 渠道 69 主、47 次、51 备；我方 0.5 |
| Claude-Kiro 【标准】/【稳定】 | 0.075 / 0.35 | 未接（可做低价 Claude） |

bingshan 在用 key 与 zhenghui 各分组接口均返回 `peak_rate_enabled=false`；模型是否按峰时计价以上游标价/账单为准（组229 实测峰时标价仍是谷价；组99 需持续核账）。我方模型自身的峰时倍率见 `models.time_tiers`。

## 5. 上游故障排查

### bingshan 的两个入口（重要）
- `https://hk.bingshan.xyz`：HK 边缘（A 记录 `93.177.76.211`），延迟低，可作备份入口。
- `https://bingshan.xyz` / `https://www.bingshan.xyz`：主域（`154.37.152.89`），面板和 API 同源，**同一批 key 通用**；**当前全部 bingshan 渠道的 `base_url` 都是主域**。

两个域是同一套 sub2api，key 不分域。**2026-11-28 16:31 起 hk 边缘整体故障**：TLS 握手正常、之后 HTTP/1.1 空回复 / h2 `PROTOCOL_ERROR`，
期间还会回 nginx 504 HTML（15s），导致站内所有 bingshan 渠道 100% 失败约 6 分钟。处置是把 12 条渠道 `base_url` 热切到主域，
60s 自动 Reload 后恢复（细节见 `docs/TROUBLESHOOTING.md` 入口层）。hk 恢复后可以切回，但没必要——主域实测首字 0.09s，够用。

```bash
# 直连上游（绕过 relay）；/api/status 在 sub2api 上是 404，用 /api/v1/keys 看是否 401（通）或空回复（挂）
curl -sS --http1.1 -m 15 -o /dev/null -w '%{http_code} %{time_total}\n' https://bingshan.xyz/api/v1/keys
# 我方最近失败
sqlite3 -readonly /mnt/data/relay/data/relay.db \
 "select datetime(created_at,'unixepoch','+8 hours'), channel_id, model, error
  from logs where status!=1 and created_at>strftime('%s','now')-3600 order by id desc limit 30;"
```

`cooldown>0` 说明路由器把某个渠道熔断了：等冷却结束，或管理端禁用/换渠道。
