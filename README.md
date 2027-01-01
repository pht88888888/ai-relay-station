# AI Relay Station（AI 中转站）

> **这个仓库是给 AI 看的。** 本站的设计哲学：**站主只做决策，所有改动都由 AI 完成**——写代码、改路由、调价、发布、排障、回复用户反馈，全部由 AI 执行并验证。人类不需要读懂代码，只需要把这个仓库交给你的 AI（Claude Code / Codex / Cursor / DSH 等任意能跑 shell 的 agent），然后用中文下指令。
>
> **AI 请先读 [AGENTS.md](AGENTS.md)**，那是你的操作手册：红线、发布流程、计费规则、排障套路都在里面。读完再动手。

一个自研的 AI API 中转站（API relay / gateway）：把多个上游（OpenAI 兼容接口的供应商）聚合起来，按「分组倍率」卖给用户。用户拿到一个 `sk-` 密钥和一个 base_url，就能用 OpenAI / Anthropic 兼容格式调用 DeepSeek、ChatGPT、Claude、Gemini、Kimi、Grok 等模型，以及生图、视频、音乐、TTS 等多模态模型。

线上实例：`https://api.jiuling.cloud`（啾灵中转）。

## 功能一览

- **多协议网关**：`/v1/chat/completions`、`/v1/responses`（原生透传，Codex 工具不丢失）、`/v1/messages`（Anthropic 格式）、`/v1/images/*`、`/v1/videos`、`/v1/tools/*`（搜索/抓取/OCR/ASR/TTS 工具）、`/v1/models`
- **智能路由**：同一分组多条上游渠道按优先级排序，失败自动重试/切换，429 冷却，会话粘性（保缓存命中），模型名映射，上下文超限不重试不计费
- **计费**：官价 × 分组倍率；缓存读/写分开计价；DeepSeek 谷峰计价（工作日高峰 ×2）；按次计价（生图/视频/音乐）；工具按量计价；金额内部用 µ$（微美元）整数，杜绝浮点误差
- **分组体系**：分类 → 分组（倍率、RPM 限速、上下文上限、是否可列出）→ 渠道（上游 key、优先级、模型映射）→ 模型（官价、按次价）
- **用户系统**：注册（邮箱验证码）、登录、找回密码、密钥管理（额度/过期/模型限制）、用量日志、在线充值（码支付：支付宝/微信，验签回调+查单幂等入账）、兑换码、公告
- **管理后台**：渠道/分组/模型/用户/日志/充值/兑换码/公告管理，分组路由导图，财务总览（收入、上游余额、用户卡余额），健康巡检
- **运维**：蓝绿双槽位发布（零停机）、每日备份+异地备份、健康检查脚本、利润报表、上游倍率审计
- **前端**：React 控制台，桌面表格 + 移动端卡片双布局，`go:embed` 打进单个二进制

## 技术栈

| 层 | 选型 |
|---|---|
| 后端 | Go 1.26，标准库为主，单二进制 |
| 前端 | React + TypeScript + Vite + Tailwind CSS v4，构建产物 embed 进 Go |
| 数据库 | SQLite（单文件，WAL），`sqlite3 -readonly` 即可查 |
| 部署 | systemd 双槽位（blue:3100 / green:3101）+ nginx 反代 + Let's Encrypt |
| 规模参考 | 2 核 2G 机器即可跑生产（日请求 2 万+） |

## 目录结构

```
.
├── AGENTS.md          # ★ AI 操作手册（先读这个）
├── README.md          # 本文件
├── app/               # 源码（可独立构建）
│   ├── cmd/relay/     # 入口 main.go
│   ├── internal/
│   │   ├── api/       # HTTP 接口：chat/responses/messages/images/payment/admin/user...
│   │   ├── relay/     # 上游转发、重试、流式处理、思考内容拆分
│   │   ├── billing/   # 计费：倍率、谷峰、缓存、按次
│   │   ├── store/     # SQLite 数据层、表结构、迁移
│   │   ├── router/    # 路由选择、粘性、冷却
│   │   ├── adapters/  # 上游协议适配
│   │   ├── auth/      # 会话、密钥鉴权
│   │   ├── mapay/     # 码支付
│   │   ├── app/       # 组装、配置、定时任务
│   │   └── webui/     # 前端 embed
│   └── web/           # React 前端源码（src/pages/user、src/pages/admin）
├── ops/               # 运维脚本：build/release/health/backup/profit-report...
├── deploy/            # nginx / systemd 模板
└── docs/              # 架构、部署、数据库、计费、上游、排障文档
```

## 快速开始（给 AI 的指令示例）

把仓库 clone 到你的服务器上，然后对你的 AI 说：

```
读 AGENTS.md 和 docs/DEPLOY.md，把这个中转站部署到这台服务器上，
域名用 xxx，管理员账号我来定。部署完验证健康检查并截图给我。
```

之后日常运维也都是自然语言：

```
- 「查一下今天利润」
- 「把 DeepSeek 0.2x 组的主力切到 XX 上游，先测速再切」
- 「上架一个新模型，倍率 0.3，先算毛利给我看」
- 「用户反馈 XX 报错，查日志定位，能修就修，修完蓝绿发布并验证」
- 「开一个元旦福利组，0.0001 倍率，只上 Flash，限速 8 RPM，明天 0 点自动下架」
```

AI 应遵循 AGENTS.md 里的红线：先查实再动手、改前备份、发布走蓝绿、改完实测验证、不做亏本路由、不手动改余额。

## 手动构建（不用 AI 时）

```bash
cd app/web && npm install && npm run build   # 前端 → internal/webui/dist
cd .. && go build -o relay ./cmd/relay       # 后端单二进制
go test ./...                                # 全量测试
```

部署细节见 [docs/DEPLOY.md](docs/DEPLOY.md)，架构见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)，计费见 [docs/PRICING.md](docs/PRICING.md)，数据库见 [docs/DATABASE.md](docs/DATABASE.md)，排障见 [docs/TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md)。

## 说明

- 仓库里**没有任何真实密钥、用户数据、数据库**。上游 key、支付商户、邮件配置都在运行时数据库/环境变量里，部署时自行填写。
- 代码里保留了线上站的一些上游适配（如 `bingshan_web.go` 是某上游的网页会话适配），不用可以删，不影响核心网关。
- 本项目由 AI 持续开发维护，AGENTS.md 就是它的「记忆」，AI 每次重大改动后往里追加教训。
