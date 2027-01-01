-- 自研中转站 · 初始 schema
-- 约定：金额一律微美元整数 µ$（1 USD = 1,000,000 µ$）；时间一律 unix 秒。
-- 改表必须新增迁移文件，不要直接改这里。

PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    username      TEXT    NOT NULL UNIQUE,
    password      TEXT    NOT NULL,                    -- argon2id PHC 串
    display_name  TEXT    NOT NULL DEFAULT '',
    email         TEXT    NOT NULL DEFAULT '',
    role          INTEGER NOT NULL DEFAULT 1,          -- 1=用户 10=管理员
    status        INTEGER NOT NULL DEFAULT 1,          -- 1=正常 2=封禁
    balance       INTEGER NOT NULL DEFAULT 0,          -- µ$
    used_balance  INTEGER NOT NULL DEFAULT 0,          -- µ$
    "group"       TEXT    NOT NULL DEFAULT '',
    blocked_models TEXT   NOT NULL DEFAULT '',          -- 账号级禁止模型，逗号分隔；gpt-* 前缀匹配
    aff_code      TEXT    NOT NULL DEFAULT '',
    inviter_id    INTEGER NOT NULL DEFAULT 0,
    request_count INTEGER NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL DEFAULT 0,
    last_login_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS tokens (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id      INTEGER NOT NULL REFERENCES users(id),
    key          TEXT    NOT NULL UNIQUE,              -- 48 位裸 key，客户端为 sk-<key>
    name         TEXT    NOT NULL DEFAULT '',
    status       INTEGER NOT NULL DEFAULT 1,           -- 1=启用 2=禁用 3=过期 4=耗尽
    quota        INTEGER NOT NULL DEFAULT 0,           -- µ$，unlimited=1 时忽略
    used_quota   INTEGER NOT NULL DEFAULT 0,
    unlimited    INTEGER NOT NULL DEFAULT 0,
    "group"      TEXT    NOT NULL DEFAULT '',
    model_limits TEXT    NOT NULL DEFAULT '',          -- 逗号分隔，空=不限
    allow_ips    TEXT    NOT NULL DEFAULT '',
    expires_at   INTEGER NOT NULL DEFAULT 0,           -- 0=永不过期
    created_at   INTEGER NOT NULL DEFAULT 0,
    last_used_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_tokens_user ON tokens(user_id);

CREATE TABLE IF NOT EXISTS groups (
    name         TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    ratio        REAL NOT NULL DEFAULT 1.0,
    listable     INTEGER NOT NULL DEFAULT 1,
    category     TEXT NOT NULL DEFAULT '',             -- 所属分类标识，空串为未分类
    rpm_limit    INTEGER NOT NULL DEFAULT 0            -- 每分钟请求上限，0=不限制
);

CREATE TABLE IF NOT EXISTS group_categories (
    name         TEXT PRIMARY KEY,
    display_name TEXT    NOT NULL DEFAULT '',
    description  TEXT    NOT NULL DEFAULT '',
    icon         TEXT    NOT NULL DEFAULT '',
    sort         INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS channels (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    name          TEXT    NOT NULL DEFAULT '',
    type          TEXT    NOT NULL DEFAULT 'openai',
    base_url      TEXT    NOT NULL DEFAULT '',
    api_key       TEXT    NOT NULL DEFAULT '',
    models        TEXT    NOT NULL DEFAULT '',         -- 逗号分隔
    "group"       TEXT    NOT NULL DEFAULT '',         -- 逗号分隔，可为多个分组服务
    priority      INTEGER NOT NULL DEFAULT 0,
    weight        INTEGER NOT NULL DEFAULT 1,
    status        INTEGER NOT NULL DEFAULT 1,          -- 1=启用 2=禁用
    setting       TEXT    NOT NULL DEFAULT '{}',       -- proxy/h2/timeout/过滤开关
    model_mapping TEXT    NOT NULL DEFAULT '',
    tag           TEXT    NOT NULL DEFAULT '',
    balance       REAL,                                -- 上游余额，仅展示
    created_at    INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS models (
    name              TEXT PRIMARY KEY,
    input_price       REAL NOT NULL DEFAULT 0,         -- $/M tokens
    output_price      REAL NOT NULL DEFAULT 0,
    cache_read_price  REAL NOT NULL DEFAULT 0,
    cache_write_price REAL NOT NULL DEFAULT 0,
    per_request_price REAL NOT NULL DEFAULT 0,         -- USD/次（图片等）
    tiers             TEXT NOT NULL DEFAULT '',        -- JSON: [{"min":0,"max":128000,"input":..},...]
    time_tiers        TEXT NOT NULL DEFAULT '',        -- JSON: [{"weekdays":[1..5],"start":"09:00","end":"12:00","multiplier":2}]
    display_name      TEXT NOT NULL DEFAULT '',
    description       TEXT NOT NULL DEFAULT '',
    kind              TEXT NOT NULL DEFAULT 'chat',     -- chat=对话模型，tool=工具能力（OCR/TTS/ASR/搜索/网页读取）
    enabled           INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS redemptions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    key         TEXT    NOT NULL UNIQUE,               -- 32 位 uuid 去横线
    name        TEXT    NOT NULL DEFAULT '',
    amount      INTEGER NOT NULL DEFAULT 0,            -- µ$
    status      INTEGER NOT NULL DEFAULT 1,            -- 1=可用 2=禁用 3=已用
    created_by  INTEGER NOT NULL DEFAULT 0,
    used_by     INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL DEFAULT 0,
    redeemed_at INTEGER NOT NULL DEFAULT 0,
    expires_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_redemptions_used_by ON redemptions(used_by);

CREATE TABLE IF NOT EXISTS logs (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id        TEXT    NOT NULL,
    user_id           INTEGER NOT NULL,
    username          TEXT    NOT NULL DEFAULT '',
    token_id          INTEGER NOT NULL DEFAULT 0,
    token_name        TEXT    NOT NULL DEFAULT '',
    channel_id        INTEGER NOT NULL DEFAULT 0,
    channel_name      TEXT    NOT NULL DEFAULT '',
    model             TEXT    NOT NULL DEFAULT '',
    endpoint          TEXT    NOT NULL DEFAULT '',
    "group"           TEXT    NOT NULL DEFAULT '',
    prompt_tokens     INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    image_count       INTEGER NOT NULL DEFAULT 0,
    cost              INTEGER NOT NULL DEFAULT 0,      -- µ$
    is_stream         INTEGER NOT NULL DEFAULT 0,
    first_token_ms    INTEGER NOT NULL DEFAULT 0,
    duration_ms       INTEGER NOT NULL DEFAULT 0,
    status            INTEGER NOT NULL DEFAULT 1,      -- 1=成功 2=失败
    error             TEXT    NOT NULL DEFAULT '',
    ip                TEXT    NOT NULL DEFAULT '',
    user_agent        TEXT    NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_logs_user_time ON logs(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_logs_time      ON logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_logs_token     ON logs(token_id, created_at DESC);
-- 模型广场：每个模型最近 50 次调用（按模型 + 自增 id 倒序取）
CREATE INDEX IF NOT EXISTS idx_logs_model_id  ON logs(model, id DESC);
-- 模型广场：今日各模型 + 分组的调用量（只扫当天区间，覆盖索引免回表）
DROP INDEX IF EXISTS idx_logs_day_model;
CREATE INDEX IF NOT EXISTS idx_logs_day_model_group ON logs(created_at, model, "group", status);
-- 模型广场：按 (模型, 分组) 取最近 50 次调用
CREATE INDEX IF NOT EXISTS idx_logs_model_group_id ON logs(model, "group", id DESC);
-- 覆盖索引：仪表盘/用量页的服务端聚合（按时间 + 求和）走索引扫描，避免逐行回表
CREATE INDEX IF NOT EXISTS idx_logs_stat_time ON logs(created_at, cost, prompt_tokens, completion_tokens);
CREATE INDEX IF NOT EXISTS idx_logs_stat_user ON logs(user_id, created_at, cost, prompt_tokens, completion_tokens);

CREATE INDEX IF NOT EXISTS idx_logs_reqid     ON logs(request_id);

CREATE TABLE IF NOT EXISTS sessions (
    token      TEXT PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    created_at INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL DEFAULT 0,
    ip         TEXT NOT NULL DEFAULT '',
    ua         TEXT NOT NULL DEFAULT ''
);

-- 日志按「小时 × 模型 × 渠道」预聚合（统计分析页用，派生表，可随时重算）
CREATE TABLE IF NOT EXISTS log_hourly (
    hour               INTEGER NOT NULL,
    model              TEXT    NOT NULL DEFAULT '',
    channel_id         INTEGER NOT NULL DEFAULT 0,
    requests           INTEGER NOT NULL DEFAULT 0,
    failed             INTEGER NOT NULL DEFAULT 0,
    prompt_tokens      INTEGER NOT NULL DEFAULT 0,
    completion_tokens  INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens  INTEGER NOT NULL DEFAULT 0,
    cache_write_tokens INTEGER NOT NULL DEFAULT 0,
    cost               INTEGER NOT NULL DEFAULT 0,
    ok_cnt             INTEGER NOT NULL DEFAULT 0,
    ok_tokens          INTEGER NOT NULL DEFAULT 0,
    ok_dur_sum         INTEGER NOT NULL DEFAULT 0,
    frt_sum            INTEGER NOT NULL DEFAULT 0,
    frt_cnt            INTEGER NOT NULL DEFAULT 0,
    lat_hist           TEXT    NOT NULL DEFAULT '{}',
    PRIMARY KEY (hour, model, channel_id)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS options (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL DEFAULT ''
);

-- 通知公告：管理员发布，用户在控制台铃铛里看
CREATE TABLE IF NOT EXISTS announcements (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    title      TEXT    NOT NULL DEFAULT '',
    body       TEXT    NOT NULL DEFAULT '',
    level      TEXT    NOT NULL DEFAULT 'info',   -- info=通知 success=好消息 warn=提醒 danger=故障
    status     INTEGER NOT NULL DEFAULT 0,        -- 1=已发布 0=草稿 2=已下线
    pinned     INTEGER NOT NULL DEFAULT 0,        -- 1=首页横幅常驻
    expires_at INTEGER NOT NULL DEFAULT 0,        -- 0=永久有效
    created_by INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_announcements_status ON announcements(status, created_at DESC);

-- 已读回执：每个用户对每条公告只记一次
CREATE TABLE IF NOT EXISTS announcement_reads (
    user_id         INTEGER NOT NULL,
    announcement_id INTEGER NOT NULL,
    read_at         INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, announcement_id)
);

-- 线路探测：定时 ping 上游 IP，记录丢包与 RTT，供后台健康页展示
CREATE TABLE IF NOT EXISTS net_probes (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    target  TEXT    NOT NULL,
    addr    TEXT    NOT NULL DEFAULT '',
    ts      INTEGER NOT NULL,
    sent    INTEGER NOT NULL DEFAULT 0,
    recv    INTEGER NOT NULL DEFAULT 0,
    rtt_avg REAL    NOT NULL DEFAULT 0,
    rtt_max REAL    NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_net_probes_ts ON net_probes(ts);
