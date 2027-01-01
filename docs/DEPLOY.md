# 部署

## 0. 前置

```bash
bash ops/install-toolchain.sh    # Go 1.26.10 / Bun 1.4.5 / Node 24（缺什么装什么）
cd /mnt/data/relay-workspace/app
go mod download
cd web && bun install
```

## 1. 构建

```bash
bash ops/build.sh
# 等价于：
#   cd app/web && bun run build          # → ../internal/webui/dist
#   cd app && go build -trimpath -ldflags '-s -w' -o ../build/relay ./cmd/relay
```

产物：`/mnt/data/relay-workspace/build/relay`（约 13MB）。

## 2. 发布（蓝绿，零中断）

```bash
bash ops/release.sh                 # 构建 + 发布
bash ops/release.sh --no-build      # 复用 build/relay
```

脚本做的事：

1. `build/relay` 复制到 `/mnt/data/relay/incoming/relay-<时间戳>`；
2. 调 `/mnt/data/relay/scripts/blue-green.sh <路径>`：
   - 选出空闲槽位（当前 green → 目标 blue）；
   - 安装二进制到 `/mnt/data/relay/bin/relay-<槽位>`，同步 systemd 单元（若变更）；
   - 启动新槽位并轮询 `/healthz`（最多 30s）；
   - 原子改写 `/etc/nginx/snippets/relay-cloud-upstream.conf` → `nginx -t` → `nginx -s reload`；
   - 用 `--resolve` 打一次公网入口校验；
   - 后台 `--drain-only` 等旧槽位 inflight 归零（上限 900s）再 stop；
   - 写 `state/active`。
   - 有长推理（如 max effort）在途时，旧槽位会等到请求自然结束或总时限（`relay.upstream_timeout_seconds`，默认 900s），期间两个槽位同时 active 属于正常。
3. 脚本最后打印公网 `/healthz` 和当前槽位。

## 3. 验收

```bash
bash ops/health.sh
curl -fsS https://api.jiuling.cloud/healthz
cat /mnt/data/relay/state/active
cat /etc/nginx/snippets/relay-cloud-upstream.conf
systemctl is-active relay-cloud-blue relay-cloud-green      # 只有一个 active
tail -30 /var/log/relay-cloud-deploy.log
```

期望：`{"ok":true,"channels":20,"models":54,...}`（以当日库为准）；槽位文件与 upstream 一致；旧槽位已 `inactive`。

## 4. 回滚

```bash
bash /mnt/data/relay/scripts/blue-green.sh --rollback
```

会启动另一槽位（里面还是上一个版本）→ 健康检查 → 切回 upstream → 等 `DRAIN_SECONDS`（默认 12s）→ 停当前槽位。

若两个槽位都被覆盖过、没有可回版本：从 `incoming/` 里挑旧包重发，或从 `bin/relay.pre-*` 恢复。

## 5. 首次/换机部署

1. 装包：`nginx`、`sqlite3`、`curl`、`certbot`；
2. 目录：`/mnt/data/relay/{bin,data,state,deploy,scripts,incoming,backups}`；
3. systemd：把 `deploy/systemd/relay-cloud-blue.service`、`relay-cloud-green.service` 装到 `/etc/systemd/system/`，`systemctl daemon-reload && systemctl enable --now relay-cloud-blue`；
4. nginx：`ops/install-config.sh` 安装本副本 `relay-cloud*` 配置和 systemd 单元，`nginx -t && systemctl reload nginx`；
5. 证书：`certbot certonly --webroot -w /var/www/certbot -d api.jiuling.cloud`（DNS 直连，HTTP-01；证书会自动续期）；
6. 数据库：从备份恢复 `data/relay.db`（见 OPS.md 恢复章节），确认属主 root、600；
7. 启动 blue，`curl http://127.0.0.1:3100/healthz`，再执行一次 `ops/release.sh` 走完整蓝绿流程。

## 6. 配置变更

- nginx/systemd 配置**改仓库**（`deploy/`），再：

```bash
bash ops/install-config.sh          # 回装到 /etc 并校验
nginx -t && nginx -s reload         # 或 systemctl daemon-reload（systemd 变更）
```

- 改完 `bash ops/sync-live-config.sh` 检查仓库与线上无 drift。

## 7. 版本与状态核对

```bash
curl -s http://127.0.0.1:3100/healthz   # blue
curl -s http://127.0.0.1:3101/healthz   # green
```

`version` 每次 Reload 增加；`loaded_at` 是快照时间；`inflight` 可用于判断能否安全停槽位。

## 8. 发布记录

每次发布脚本都会追加到 `/var/log/relay-cloud-deploy.log`；重要版本同时记到 [CHANGELOG.md](CHANGELOG.md)。

## 9. 邮箱验证与码支付：首次/换机准备

新接入（2026-12-18）的代码会注册 `/api/auth/email/send`、`/_relay_mail/*`、`/api/payment/*`、`/api/topup/*`。首次部署或换机时，**先备好下列运行资源，再跑蓝绿发布**：

1. **码支付凭据**：从本机已封存的 `/etc/credstore.encrypted/harbor-mapay` 解封出 `{"pid","secret"}`，写入 `/mnt/data/relay/state/mapay.json`，属主 root、权限 600；内容不要回显。没有该文件时充值接口返回“暂未开放”。
2. **邮件 token**：生成 64 位 hex 写入 `/mnt/data/relay/state/mail_token`（0600）。
3. **50m 邮局工作进程**（hkcn2-50m）：
   - 目录 `/opt/apps/relay-post/` 放 `deploy/post/relay_post.py`（644）；
   - 安装 `deploy/systemd/relay-post.service` 到 `/etc/systemd/system/`；
   - 用 `systemd-creds encrypt --with-key=host --name=relay-post - -` 把 token 封存到 `/etc/credstore.encrypted/relay-post`（600）；
   - `systemctl daemon-reload && systemctl enable --now relay-post`；
   - 该服务以 DynamicUser 运行，使用本机 Postfix 25 端口发信，出站只允许 localhost 和 `<BUILD_IP>/32`。
4. **nginx**：仓库 `deploy/nginx/relay-cloud-proxy.conf` 已含 `/_relay_mail/(?:pull|ack)` 的 IP 白名单（仅 `<PROD_IP>`）+ 反代；`ops/install-config.sh` 回装后 `nginx -t && systemctl reload nginx`。
5. **备份数据库**：`bash ops/backup-db.sh`（新增表 `email_codes`/`mail_jobs`/`topups` 由启动迁移创建），再 `bash ops/release.sh`。
6. **验收**：`curl -fsS https://api.jiuling.cloud/healthz`；登录后在 `/topup` 看到“在线充值”和支付宝/微信选项即已启用；`systemctl is-active relay-post`（50m）active，journal 无 “mail bridge temporarily unavailable”。

换机时若商户/发信凭据不可迁移，只能重新封存新凭据；不要复制明文凭据到仓库或新主机未加密文件中。
