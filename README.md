# GatePulse

**面向 AI 网关与中转站的轻量实时体验雷达 + 零探针成本公开状态页。**

单个无 CGO Go 二进制（内置 React 前端），默认 SQLite 开箱即用，大站/K8s 可切 PostgreSQL，不耦合 Kubernetes 或特定监控栈。

## 核心能力

1. **三套独立事实关联分析**：区分 **用户最终体验（`request_model`）**、**供应商尝试质量（`attempt_model_provider`）** 与 **密钥/订阅池状态（`attempt_model_key` + `supply`）**，一眼分辨：
   - **多用户穿透受损**（置顶热点流 + 穿透快报）
   - **Failover 已救回的供给侧隐患**（用户无感，独立进入「供给侧风险榜」）
   - **单用户脚本循环 / 调用方本地限额**（自动降权，绝不误触公开状态页红灯）
2. **订阅计划额度打满推断与 30 天抗污染校准**：
   - 优先核实 CCHP 库内直接事实（`provider_key_suppressions`、`upstream_balance_paused_at`、新鲜有限 `published_balance`、`local_quota`）；
   - 对无余额接口的订阅渠道（如 Coding Plan），结合断崖突变、消耗逼近、同模型健康对照、同池多模型连坐、周期记忆与可选渠道标注进行确定性评分；
   - 支持一键人工核实（`确认：订阅打满` / `上游波动` / `误报`），用 MAD 离群剔除 + 14 天半衰期加权中位数自动校准经验上限，>20% 突变自动进入 3 周期隔离区。
3. **物理隔离的零探针公开状态页（`/status`）**：
   - 生产部署支持 `--role=internal` 与 `--role=public` 双进程/双容器物理隔离；
   - 公开进程零私有库与网关凭据，仅只读加载原子写入的脱敏快照，提供 `ETag / 304`、有界 IP/全局限流、独立 `ValidUntil` 新鲜度降级与定时维护横幅。
4. **松耦合生态对接**：
   - 原生输出兼容 SreNautix `generic-webhook` 的稳定告警载荷（严格 `firing`/`resolved` + 有序 per-episode Outbox）以及 Telegram / 通用 Webhook 快报；
   - 契约已预留只读 `external_signals[]` 槽位，供二期接入 Telegram 社群讨论簇做内外交叉印证。

## 5 分钟本地快速体验（内置多场景 Demo）

```bash
make build
./bin/gatepulse --role=all
```

打开浏览器：
- 对内实时雷达管理台：`http://127.0.0.1:8080/`（本地默认账号 `admin` / 密码 `admin`，生产请通过 `GATEPULSE_ADMIN_PASSWORD` 或 `auth.mode: header` 配置）
- 对外零探针状态页：`http://127.0.0.1:8080/status`

## 接入真实 CCHP 生产库（只读副本）

1. 在 CCHP PostgreSQL 执行初始化只读聚合函数包与权限核对脚本：
   - [integrations/cchp/postgres/001_pulse_read_v1.sql](integrations/cchp/postgres/001_pulse_read_v1.sql)
   - [integrations/cchp/postgres/verify_permissions.sql](integrations/cchp/postgres/verify_permissions.sql)（确认 `table_select_count = 0`）
2. 复制 `config.example.yaml` 为 `config.local.yaml`，设置 `gateway.type: cchp` 与指向只读副本（如 `cchp-postgres-ro`）的 `gatepulse_reader` DSN。
3. 可选开启 `metrics`（VictoriaMetrics/Prometheus）与 `logs`（Loki）补齐代理出口失败归因；可选开启 `notify.srenautix` 无缝推给 SreNautix `generic-webhook`。

## 开发调试与版本发布策略

- **本地热更新连线上真实数据（50ms）**：运行 `make dev-live`（[scripts/dev-live.sh](scripts/dev-live.sh)）即可通过只读隧道代理线上 API，在本地 Vite 实时调优界面，无需反复构建镜像。
- **双轨版本号管理**：
  - **日常持续发布**：直接推送 `main` 分支，CI 走单架构 `linux/amd64` 极速通道产出 `ghcr.io/zzhihon/gatepulse:sha-<short7>@sha256:<digest>` 滚动上线，**不创建新 Git Tag、不递增 SemVer 版本号**。
  - **正式里程碑发版**：仅在阶段功能稳定并准备发布多架构镜像（`linux/amd64,linux/arm64`）与 Release Notes 时手动打 SemVer Tag（如 `v0.3.1`、`v0.4.0`）。

## Docker Compose 部署

- 单容器快速启动：`docker compose -f deploy/docker/docker-compose.yml up -d`
- 双容器物理隔离（推荐生产）：`docker compose -f deploy/docker/docker-compose.isolated.yml up -d`

详细设计契约见 [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)。
