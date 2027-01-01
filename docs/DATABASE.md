# 数据库

`/mnt/data/relay/data/relay.db`，SQLite（WAL），约 128MB。金额单位 µ$。

## 表

| 表 | 说明 |
|---|---|
| `users` | 用户：`balance`、`used_balance`、`group`、`role`(1 用户/10 管理)、`status`(1 正常/2 禁用)、`blocked_models`（账号级禁止模型，逗号分隔，如 `gpt-*`）、`request_count` |
| `tokens` | API key：`key`（48 位裸串，无 `sk-`）、`quota`、`used_quota`、`unlimited`、`group`（覆盖用户分组）、`model_limits`、`allow_ips`、`expires_at` |
| `channels` | 上游渠道：`base_url`、`api_key`、`models`（逗号分隔）、`group`（可售分组）、`priority`、`weight`、`status`（1 启用 / 2 禁用 / 0 历史停用）、`setting`（JSON）、`model_mapping`、`tag`、`balance`（展示用） |
| `groups` | 分组：`name`（主键）、`display_name`、`ratio`（倍率）、`listable`、`category`、`rpm_limit`（每分钟请求上限，0=不限） |
| `group_categories` | 分组分类（前端展示） |
| `models` | 模型定价：`input_price`、`output_price`、`cache_read_price`、`cache_write_price`、`per_request_price`（USD/1M 或 USD/次）；`time_tiers`（谷峰 JSON：`weekdays/start/end/multiplier`，基准价是谷时，命中峰时整单 ×multiplier）、`description`、`enabled`；`kind` 区分 `chat`（对话模型）/ `image`（只能走 `/v1/images/*` 的图片模型，对话接口直接 400 引导）/ `tool`（OCR·TTS·ASR·搜索·网页读取，走 `/v1/tools/*`，不出现在模型列表） |
| `logs` | 每笔请求：`request_id`、`user_id`、`token_id`、`channel_id`、`model`、`prompt_tokens`、`completion_tokens`、`cache_*`、`cost`、`is_stream`、`first_token_ms`、`duration_ms`、`status`(1 成功/2 失败已扣/0 失败)、`error`、`created_at` |
| `log_hourly` | 按小时聚合（仪表盘用） |
| `sessions` | 登录会话：`token`、`user_id`、`expires_at` |
| `announcements` / `announcement_reads` | 公告 |
| `redemptions` | 兑换码 |
| `options` | 站点配置（键值）；`payment.enabled`、`register.enabled` 等 |
| `email_codes` | 注册邮箱验证码：`email`、`code_hash`(sha256(email:code))、`created_at`、`expires_at`、`attempts`、`used` |
| `mail_jobs` | 待发邮件队列（由邮局拉取）：`id`(32hex)、`email`、`code`、`purpose='register'`、`created_at`、`claimed_until` |
| `topups` | 码支付在线充值订单：`id`(JL+32hex)、`user_id`、`cents`、`micros`、`method`(alipay/wxpay)、`created_at`、`status`(pending/paid)、`trade_no`、`paid_at`、`checked_at` |

索引：`logs(created_at)`、`logs(user_id, created_at)`、`logs(token_id)`、`logs(request_id)`、`logs(model, created_at)` 等。

## 常用查询

```sql
-- 今日收入（剔除站长）
select round(sum(cost)/1e6,4) usd, count(*) n
from logs where status=1 and user_id<>1
 and created_at>=strftime('%s','now','start of day','+8 hours','-8 hours');

-- 最近失败
select datetime(created_at,'unixepoch','+8 hours') t, channel_id, model, error
from logs where status!=1 order by id desc limit 20;

-- 模型定价
select model, input_price, output_price, cache_read_price, cache_write_price
from models order by model;

-- 分组倍率
select name, ratio, listable from groups order by ratio desc;

-- 渠道健康
select id, name, status, priority, weight, group from channels order by status desc, id;

-- token 用到哪些分组
select "group", count(*) from tokens group by 1 order by 2 desc;

-- 在线充值订单（最近 20 笔）
select datetime(created_at,'unixepoch','+8 hours') t, id, user_id, cents, method, status, trade_no, paid_at
from topups order by created_at desc limit 20;

-- 某用户今日充值合计（分）
select coalesce(sum(cents),0) from topups
where user_id=? and created_at>=((strftime('%s','now')+8*3600)/86400)*86400-8*3600;

-- 最近注册验证码发送记录
select datetime(created_at,'unixepoch','+8 hours') t, email, used, attempts from email_codes order by id desc limit 20;

-- 邮件队列积压
select id, email, created_at, claimed_until from mail_jobs order by created_at;
```

## 写库注意事项

- 先 `bash ops/backup-db.sh`；
- 表结构由 `internal/store` 启动时自动迁移（`schema.sql` + 新增迁移文件 `payments.sql`），不要手工改 schema；
- `topups` 已支付订单不要回改状态；漏单先走 `POST /api/topup/check`（验签查单）或核对码支付后台 `trade_no`，退款走人工登记；
- 直接 `update groups set ratio=...` 之后必须让快照重载：调管理端任意保存接口，或重启当前槽位（不推荐）。`ops/` 里没有直接改库的脚本，改价请走管理 API；新建分组也应走 `POST /api/admin/group/save {"create":true,...}` 或管理端「分组与分类」，避免漏掉快照重载。
- WAL 文件不能单独备份；用 `sqlite3 .backup`。
