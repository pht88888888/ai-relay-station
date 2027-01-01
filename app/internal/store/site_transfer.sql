-- 新站接收旧站余额转站码（2026-12-18）
-- 旧站转站码不固定金额；新站调用旧站 claim 成功后，把实际到账金额记入本表并加余额。
-- code 唯一：同一张转站码只能绑定一个已入账的新站账号；claim_key 用于旧站侧幂等重试。
CREATE TABLE IF NOT EXISTS site_transfer_claims (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    code               TEXT    NOT NULL UNIQUE,
    user_id            INTEGER NOT NULL,
    amount             INTEGER NOT NULL DEFAULT 0,
    old_site_user_id   INTEGER NOT NULL DEFAULT 0,
    old_site_username  TEXT    NOT NULL DEFAULT '',
    claim_key          TEXT    NOT NULL,
    created_at         INTEGER NOT NULL DEFAULT 0,
    credited_at        INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_site_transfer_claims_user ON site_transfer_claims(user_id, credited_at);
