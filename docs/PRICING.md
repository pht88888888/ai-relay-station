# 计费与毛利

## 1. 口径

- 单位 **µ$**（微美元）：`1 USD = 1,000,000`。库里 `cost/balance/quota` 全是整数 µ$。
- 单笔成本：`cost = Σ(模型单价 × 用量) × 分组倍率`，四舍五入。
- 模型单价（`models` 表，USD / 1M tokens）：`input_price`、`output_price`、`cache_read_price`、`cache_write_price`；图片模型用 `per_request_price`。
- **Anthropic 1 小时缓存写入单独计费**：`cache_write_price` 是 5 分钟缓存写入价；上游 1 小时写入按输入价 2×收费（Sonnet 5.6 `$4/M`、Opus 5.5 `$8/M`）。网关从 `usage.cache_creation.ephemeral_1h_input_tokens` 拆出 1h 部分，按 `max(2×input_price, cache_write_price)` 计费，5m 部分仍按 `cache_write_price`。不能把 1h 写入套用 5m 单价，否则我方 0.5× 售价会低于上游 0.35× 成本。
- 分组倍率（`groups.ratio`）：请求分组 = `token.group` 优先，否则 `user.group`。
- 按次/按量计价：`models.per_request_price > 0` 时按 `per_request_price × 计量单位数 × 分组倍率` 结算（图片按张）。DeepSeek 工具接口（`/v1/tools/{search,fetch,ocr,tts,asr}`）走对应能力模型（`deepseek-search` 等，`kind=tool`），日志 `endpoint` 记工具路径、`model` 记能力模型、`image_count` 记计量单位数，方便和对话调用分开对账。
- 全家桶按量口径（2026-12-25 老大拍板，与上游同口径）：search/fetch 按次，单位价 $0.01/次；OCR 按页（响应 `page_count`），$0.003/页；ASR 按秒（响应 `duration_ms` 向上取整），$0.0005/秒；TTS 按字（请求 `text` 字符数），$0.001/字。以上再乘分组倍率（🚀DeepSeek 0.6 时用户实付 search/fetch $0.006/次、OCR $0.0018/页、ASR $0.0003/秒、TTS $0.0006/字）。上游冰山官key 2026-12-25 调价后五件套统一 0.4 倍率实扣：search/fetch $0.002/次、OCR $0.0006/页、ASR 约 $0.000087/秒、TTS 约 $0.00022/字，均低于本站售价。

## 2. 收入口径

- 收入 = 当日 `logs.cost` 之和，**剔除 `user_id=1`（站长本人）**。
- 失败/中断请求若已结算也会计入（确实是客户余额被扣的钱）。
- 旧站导入的历史日志（2026-11-10 起）也在 `logs` 里，按 `created_at` 过滤即可。

## 3. 成本口径

- 用**上游真实扣费**，不要用我方倍率反推（上游会改价）。
- 按上游 key 维度取账单，再按模型拆：
  - bingshan：`GET /api/v1/usage/stats?...&api_key_id=<id>` → `total_actual_cost`（`model=` 会被忽略）
  - claudex：同接口（key id 从 `/api/v1/keys` 反查）
  - zhenghui：`GET /api/v1/usage/stats?...&api_key_id=<id>` → `total_actual_cost`
  - niucodes/claudecodes：`GET /api/log/token?p=1&page_size=1000`（用 API key）按 `model_name` 汇总 `quota/500000`，或账号级 `/api/log/self/stat`
- 多个渠道共用同一把上游 key 时，**成本只算一次**，按各渠道请求数分摊，否则毛利会被腰斩（2026-12-15 核对：当前启用渠道各用自己的 key；历史 15/46、18/24/41 已拆开/停用）。
- 站长自用：收入剔除后，成本也应剔除对应部分（按自用请求的上游成本估）——两种口径要一致，报表默认两边都排。

一键：`python3 ops/profit-report.py`

## 4. 毛利率与体检

毛利率 = `(收入 − 成本) / 收入`。

- 标称判断：我方分组倍率 > 上游 `rate_multiplier`。
- **实测判断**：`python3 ops/rate-audit.py`，用今日上游真实账单算每个渠道的毛利，负数即倒挂（退出码 2）。

标称倍率（2026-12-15 复核；bingshan/zhenghui 面板，上游会调整，仅作参考）：

| 渠道 | 我方 | 上游 | 标称毛利 |
|---|---:|---:|---:|
| 9 GPT-Plus（BS VIP 组24） | 0.12 | 0.055 | 54.2% |
| 10 GPT 官key | 0.30 | 0.22 | 27%（已下线） |
| 11 Claude-CCMAX（已删除，上游 unknown provider） | **1.20** | 0.75（公开 0.55，待谈） | — |
| 14 GPT-Pro（BS VIP 组30） | 0.20 | 0.11 | 45.0% |
| 59 GPT-FAST（BS VIP 组37） | 0.30 | 0.14 | 53.3% |
| 70 DeepSeek 官key（Zhenghui 组99） | 0.60 | 0.36 | 40%（2026-12-19 10:06 起停用备份） |
| 15 DeepSeek 官key（Bingshan 组2） | 0.60 | 0.36（账号专属；公开 0.40） | 40%（2026-12-21 10:42 起当前启用；仅四个 Flash 模型，无 Pro/tools） |
| 92 DeepSeek 新模低价（ZG 组276） | 0.20 | 0.10 | 50%（2026-12-19 11:32 起） |
| 98 Claude Opus 5.5 / Sonnet 5.6（Bingshan 组142） | 0.50×官价 | 0.35 | 30%（同一 Claude 分组；仅 `/v1/messages`，模型 `claude-opus-5-5`/`claude-sonnet-5-6`；2026-12-22 起 1h 缓存写按 2×输入价单独计费，修复此前少收） |
| 71 一折DeepSeek 主渠道（Zhenghui 组229） | 0.10 | **0.05（全谷；标称 0.2x，账号 override）** | 谷 50% / 峰 **75%** |
| 24（旧）/74（VIP）一折DeepSeek 备用（组22） | 0.10 | 0.05（谷峰） | 50%（列表名 `deepseek-flash`/`deepseek-v4.1-flash`，但一折主渠道仍是 71） |
| 49 / 75 GLM | 0.60 | 0.35 | 42%（Kimi 渠道 50 已删，VIP 无组18） |
| 51 Grok Ultra（旧主站 bingshan 组33） | 0.50 | 0.14（账号特价） | 72% |
| 69 Grok Ultra（Zhenghui 组25） | 0.50 | 0.17 | 66% |
| ~~57 GPT Image~~ | — | — | **已删除**（VIP 组29 图片生成超时，旧站渠道已清空；当前无图片渠道） |

### 一折DeepSeek 与 DeepSeek 峰时（2026-12-15）

> **2026-12-20 更新**：分组已改名 **DeepSeek 特价 0.1x**（展示名「DeepSeek 1017 · 0.1x」），倍率 **0.1**，RPM 上限 **18**；60 个令牌、117 个用户、3 条渠道和默认分组已同步迁移，历史日志保留旧分组名。
>
> **2026-12-18 更新**：分组已改名 **福利组0.001x**，倍率 **0.001**，RPM 上限 **18**；2026-12-18 12:41 起仅启用渠道 24（旧站 bingshan 组22，0.05），渠道 80（zg 组265，0.015）停用留作备份，备用渠道 81 已删除。以下 12-15/12-17 的售价、渠道和毛利数据为当时记录，不要当作现行价格。
>
> **2026-12-19 更新**：0.6 官key组从 Zhenghui 组99（渠道 70，0.36）切到 Bingshan 组2（渠道 15，0.40）；70 停用留备份。
>
> **2026-12-19 11:18 更新**：Bingshan 组22 故障，福利组切回 Zhenghui 组229（渠道 91，0.05，两个模型名→1017）；Bingshan 24、ZG 80 停用。福利组 0.001 仍严重倒挂。

- 分组 `一折DeepSeek`：倍率 **0.10**、展示「DeepSeek非官方渠道0.1倍」；此前叫 `0.8折DeepSeek`、0.12。
- 模型 `deepseek-flash` / `deepseek-v4.1-flash` / `deepseek-v4.1-flash-1017` / `deepseek-v4.1-flash-1214` / `deepseek-v4-pro` 的 `models.time_tiers` 都是工作日 09–12、14–18 **×2**（基准价 = 谷时价）。
- 一折组路由：
  - `deepseek-flash`、`deepseek-v4.1-flash`（列表只展示 `deepseek-flash`，旧名去重）→ **渠道 71**，`model_mapping` 到上游 `deepseek-v4.1-flash-1017`，上游组229 **输入/输出全谷 1/4、但缓存读 0.04（官方是 0.02）**；
  - 谷时：输入/输出卖 0.10 vs 成本 0.05 = 50%，但缓存卖 0.002 vs 成本 0.002 = **0%**；峰时输入/输出 75%、缓存 **50%**（权重上缓存占大头，所以整组实际约 49%）。
  - `deepseek-v4-pro` 已从一折组下架（bingshan 组22 无货，曾连续 404）；现在只在 0.6 官key组（2026-12-19 10:06 起为渠道 15）提供。
- 0.6 官key组（2026-12-19 10:06 起为渠道 15；此前 70）和备用渠道 66 走官方峰谷：输入/输出/缓存都是谷 1/4/0.02、峰 2/8/0.04（per-request 账单实测），我方模型同样峰时 ×2。组229（渠道 71）只是输入/输出全谷，**缓存读被多收一倍**，需找 zhenghui 核对。
- `/v1/models` 去重规则：同分组已有新名 `deepseek-flash` 时，旧名 `deepseek-v4.1-flash` 不再出现在列表，但仍可路由。

### 2026-12-15 BS VIP 迁移后的上游费率

VIP（`nb.vip.bingshan.xyz`，账号 id3，独立余额）当前有效费率（来自 `/api/v1/usage` 的 `rate_multiplier` 实测）：22=0.05、24=0.055、30=0.11、37=0.14、11=0.5、17=0.35、33=0.14、47=0.45、29=1。
VIP 新渠道 72/73/74/75/76/77 承载组 24/30/22/17/37/47（旧备份渠道 9/14/24/49/59/61 已删除）；旧主站全部渠道已删（含 57 GPT Image）；11 Claude/50 Kimi/51 Grok/58 Nano Banana 已删除。
- Plus：0.055 / 0.12 → 54.2%（原按 0.06 算 50%）
- Pro：0.11 / 0.20 → 45.0%（原 0.12 → 40%）
- FAST：0.14 / 0.30 → 53.3%（原 0.15 → 50%）
- GLM：0.35 / 0.60 → 41.7%
- DeepSeek 非官（渠道24，备用）：0.05 / 0.10 → 50%
- Gemini 4：2026-12-19 16:31 起 ZG 上游 0.85×官价，我方卖 1.0×官价 → 15%；此前为 Claudex/旧主站 0.45×官价、卖 0.8×官价。
- DS 一折仍按组229；0.6 官key 2026-12-19 10:06 起按 Bingshan 组2（0.40）计算，此前为 Zhenghui 组99（0.36）。

### Gemini 4（2026-12-10 起改为按量计费）

> **2026-12-19 16:31 更新**：Gemini 4 切到 ZG Gemini-ultra（0.85×官价），基价对齐 ZG 列表价，分组倍率 1.0，最终卖 1.0×官价；当前售价 hydrogen 1.5/7.5/0.075、neon 3/15/0.15，标称毛利 15%。下方 12-10 表为历史。

上游从 claudex（按次）换成 **bingshan 组 47**（按 token，我方实付 0.45×官价），我方定价 = **官价 × 0.8**：

| 模型 | 输入 $/M | 输出 $/M | 缓存读 $/M | 上游成本 | 毛利 |
|---|---:|---:|---:|---:|---:|
| gemini-4-neon | 2.40 | 12.00 | 0.12 | 1.35 / 6.75 | ~44% |
| ~~gemini-4-carbon~~ | — | — | — | — | **2026-12-11 下架**：上游组 47 已无该模型，claudex 余额不足 |
| gemini-4-hydrogen | 1.20 | 6.00 | 0.06 | 0.675 / 3.375 | ~44% |
| gemini-3.8-flash | 按次 $0.0112（冰山无此模型，走 claudex 兜底） | | | | ~0 |
| gemini-4-argon | 按次 $0.02986（冰山无此模型，走 claudex 兜底） | | | | ~0 |

2026-11-24 18:40 实测快照（`profit-report.py --by channel`，收入已剔除站长自用）：

| 渠道 | 收入$ | 成本$ | 毛利率 |
|---|---:|---:|---:|
| ChatGPT-Pro 高缓存 | 46.30 | 20.09 | 56.6% |
| DS组22 · deepseek-v4.1-flash | 26.40 | 8.92 | 66.2% |
| Bingshan · DeepSeek 全家桶 | 25.67 | 13.24 | 48.4% |
| GPT 渠道 | 17.67 | 7.25 | 59.0% |
| Niucodes · DeepSeek 快速 | 15.00 | 2.95 | 80.3% |
| ChatGPT 官key | 5.33 | 3.67 | 31.2% |
| Niucodes · Gemini 4 | 5.82 | 0.41 | 92.9% |
| Bingshan · GPT Image 2.6 | 2.60 | 1.10 | 57.7% |
| **Claude-CCMAX 满血版** | 1.29 | 1.37 | **−6.3%** |
| 合计 | 147.26 | 59.12 | 59.9% |

> Claude 当天仍是负数，是因为当天历史请求按旧倍率 0.8 计的费；18:13 改 1.2 之后的新请求才享受 29% 毛利，次日快照会转正。

成本口径的细节：
- bingshan/claudex 的 usage 接口只能按 key 汇总（`model=` 被忽略），所以**按模型成本是按 base cost 权重分摊的**；总额精确，单模型是近似。
- niucodes/claudecodes 是同一 sub2api 账号，用 `stat` 总额算一份；`/api/log/token` 分页有 bug（每页都是第一页），不能累加。
- 多渠共享一把 key（15/46、18/24/41）同样只算一次，按权重分摊。
- 站长自用：收入剔除，成本按 base 占比同步剔除。

## 5. 改价流程

1. `python3 ops/rate-audit.py` 看现状与倒挂；
2. 在管理端「分组与分类」改 `ratio`，或 `POST /api/admin/group/save {"name":"...","ratio":1.2}`；新建分组可直接在管理端点「新建分组」，或 `POST /api/admin/group/save {"name":"...","create":true,"display_name":"...","ratio":0.5,"category":"claude"}`（`create:true` 才新建，重名返回 409；不带 `create` 只更新已存在分组）；
3. 确认快照重载（`/healthz` 的 `version` 增加）；
4. 抽样验证：用临时 key（分组设为目标分组）打一笔小请求，检查 `logs.cost / 基准价 ≈ 新倍率`；
5. 清理测试 key/日志/余额变动；
6. 记到 [CHANGELOG.md](CHANGELOG.md)。

## 6. 事件：Claude 倒挂（2026-11-24）

- 现象：Claude 模型毛利 −6.3%。
- 根因：上游 CCMAX 组倍率从 0.6 涨到 **0.85**，我方仍卖 0.8；模型单价本身与上游一致（$2/$10、$4/$20），没有写错。
- 处理：分组倍率 0.8 → **1.2**（实测扣费 1.194 倍），毛利回到 29%。
- 教训：`rates.json` 这类静态倍率表会过期，成本必须以上游账单为准；改价前跑 rate-audit。
