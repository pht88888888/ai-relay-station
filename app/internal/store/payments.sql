-- 邮箱注册验证码、外发邮件队列与码支付充值订单（2026-12-18）
CREATE TABLE IF NOT EXISTS email_codes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    email      TEXT    NOT NULL,
    code_hash  TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    used       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_email_codes_email ON email_codes(email, created_at);

CREATE TABLE IF NOT EXISTS mail_jobs (
    id            TEXT    PRIMARY KEY,
    email         TEXT    NOT NULL,
    code          TEXT    NOT NULL,
    purpose       TEXT    NOT NULL DEFAULT 'register',
    created_at    INTEGER NOT NULL,
    claimed_until INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_mail_jobs_created ON mail_jobs(created_at);

CREATE TABLE IF NOT EXISTS topups (
    id         TEXT    PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    cents      INTEGER NOT NULL,
    micros     INTEGER NOT NULL,
    method     TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    status     TEXT    NOT NULL DEFAULT 'pending',
    trade_no   TEXT    NOT NULL DEFAULT '',
    paid_at    INTEGER NOT NULL DEFAULT 0,
    checked_at INTEGER NOT NULL DEFAULT 0,
    pay_code   TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_topups_user ON topups(user_id, created_at);

-- 人工确认到账审计（2026-12-18）
-- 只记录管理员对 pending 订单的人工审批；系统自动入账不写本表。
CREATE TABLE IF NOT EXISTS topup_approvals (
    topup_id        TEXT    PRIMARY KEY REFERENCES topups(id),
    admin_id        INTEGER NOT NULL,
    admin_username  TEXT    NOT NULL DEFAULT '',
    note            TEXT    NOT NULL DEFAULT '',
    manual_trade_no TEXT    NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_topup_approvals_time ON topup_approvals(created_at);

-- 忘记密码邮箱验证码（2026-12-19）
-- 与注册验证码分开存放，避免注册码被用于重置密码或反之。
CREATE TABLE IF NOT EXISTS password_reset_codes (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    email      TEXT    NOT NULL,
    code_hash  TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    used       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_password_reset_codes_email ON password_reset_codes(email, created_at);
CREATE INDEX IF NOT EXISTS idx_password_reset_codes_user ON password_reset_codes(user_id, created_at);

-- 上游余额提醒状态（2026-12-19）
-- 低于阈值时记录 below=1 和 last_sent_at，避免每次巡检重复发信。
CREATE TABLE IF NOT EXISTS balance_alert_state (
    provider     TEXT    PRIMARY KEY,
    below        INTEGER NOT NULL DEFAULT 0,
    last_sent_at INTEGER NOT NULL DEFAULT 0,
    updated_at   INTEGER NOT NULL DEFAULT 0
);
