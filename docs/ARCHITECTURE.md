# GatePulse 架构与工程设计规范

> 本文档融合项目前期访谈定稿与 Codex (`gpt-6.3-astra`) 对 `claude-code-hub-plus`、`cchp-k8s-ops`、`SreNautix` 一手源码的核实结果，作为 GatePulse 首版实现的权威设计契约。

## 1. 产品定位与核心原则

**GatePulse** 是面向 AI 网关/中转站站长与渠道运维的独立轻量监测平台，在一个无 CGO 的 Go 单二进制中同时提供两面能力：

1. **对内实时态势雷达（`/`）**：基于真实网关流量、失败转移、供应商账户状态与历史消耗曲线，区分「用户无感自愈（failover rescued）」「单用户脚本循环（single-user loop）」与「多用户真实穿透受损」，重点识别隐藏订阅计划额度打满、上游故障、代理出口异常、认证失效和用户侧限额拦截。
2. **对外脱敏公开状态页（`/status`）**：完全基于真实流量的**零探针成本**模型可用性状态页，通过独立进程（`--role=public`）与单向原子脱敏快照实现物理隔离。

### 三项不可突破的架构原则

- **三套独立事实再关联**：将 **用户体验（`request_model`）**、**供应商尝试健康（`attempt_model_provider`）** 和 **密钥/订阅池消耗与状态（`attempt_model_key` + `supply`）** 独立建模，绝不跨粒度混加。
- **确定性规则先行，LLM 仅按需解释**：后台轮询零 LLM 消耗；推断模型最高只到 `suspected`，只有受控事实或人工核实可升级为 `confirmed`；LLM 严禁改写状态机、校准基线或公开状态。
- **公共状态页物理隔离**：生产模式运行 `--role=internal` 与 `--role=public` 两个独立进程，`internal/publicserver` 包在编译期通过依赖边界测试禁止导入任何私有存储、网关适配器或通知模块。

## 2. 基于 CCHP 源码核实的 6 项关键口径

| 实证事实 | GatePulse 遵循的口径 |
|---|---|
| `10004 = Forbidden`，实际额度拒绝返回 `10005 = RateLimited`；`20004 = BillingInsufficient`，`20018 = BillingOverdraftLimitExceeded` | 额度拒绝优先看 `rate_limit_source` + `quota_scope_type` + `quota_metric` + `10005`，不拿 `10004` 当额度耗尽 |
| `usage_logs.provider_cost_units` 主要记录内部内容审核成本 | 供应商真实消耗读 `usage_attempts.supplier_cost_units`（`NULL` 计入 `unknown_cost_count`），用户结算读 `usage_logs.cost_units` |
| `provider_keys.upstream_balance_paused_at` 表示低于余额下限 | 判为 `confirmed_balance_paused`（暂停调度），不等同于余额归零；余额归零需看新鲜且有限的 `published_balance` |
| `usage_logs.health_outcome` 与 `usage_attempts.health_outcome` 已存在 | 健康率分母仅取 `health_outcome IN ('success','failure')`；`usage_attempts.result` 取值 `succeeded/failed/hedge_lost` |
| `usage_logs` 无 `quota_scope_id`；`usage_attempts` 无独立 `network_route`/`proxy_failure` 列 | 供给侧本地拒绝归因到 scope 类型；精确代理出口归因由可选 Prometheus/VM（`network_route="proxy"`）与 Loki（`executor_upstream_proxy_failure`）补证 |
| `1 credit = 10^10 units`，PostgreSQL `SUM(bigint)` 返回 `numeric` | Go 单值 `int64`，累计运算使用 `math/big.Int`，JSON 与 SQLite 存储规范十进制字符串，禁止 `float64` / JS `Number` 承载原始 units |

## 3. CCHP PostgreSQL `pulse_read` 只读函数包

位于 `integrations/cchp/postgres/`，提供 4 个版本化只读聚合函数（左闭右开 UTC 窗口 `[from_at, to_at)`，单次上限 5 分钟，回看上限 25 小时，调用方在 `BEGIN READ ONLY` 事务中先设 `SET LOCAL statement_timeout = '2s'` 与 `lock_timeout = '100ms'`）：

1. `pulse_read.traffic_v1(from_at, to_at)`：分别聚合 `usage_logs`（`request_origin='client'` 且排除 replay follower）与 `usage_attempts`，按 `UNION ALL` 输出 4 个 `grain`（`request_model` / `request_model_provider` / `attempt_model_provider` / `attempt_model_key`），支持 `started_at >= $1 AND started_at < $2` 分区裁剪。
2. `pulse_read.top_users_v1(from_at, to_at)`：固定 Top 20，默认仅返回窗口内顺序匿名代号 `U01..U20`（零 PII），单用户至少 3 次异常才入榜。
3. `pulse_read.supply_v1()`：按 `row_kind = key | policy | binding` 分行返回供应商密钥、余额（`published_balance`）、有效抑制（`provider_key_suppressions`）、供给侧限额策略（`quota_policies`）与分组绑定（`provider_key_provider_group_bindings`），避免多对多笛卡尔积。
4. `pulse_read.error_summary_v1(from_at, to_at)`：仅异常触发调用，输出固定枚举签名、HTTP 状态码与预置中文模板，绝不返回原始 `error_message` 或错误响应体。

## 4. 现象状态机、六类原因推断与 30 天额度校准

### 4.1 状态机与热度评分
- **三维独立**：`lifecycle (emerging | degraded | resolved)` × `cause (quota | balance | auth | egress | upstream | model_supply | caller_quota | billing | unknown)` × `confidence (observed | suspected | confirmed)`。
- **稳定指纹**：`SHA256(source_id | entity_kind | entity_ref | model_ref | cause_family)`，同一指纹解决后 30 分钟内复发复用现象并新建 episode；间隔 ≤10 分钟同类合并。
- **降权防误报**：`affected_users == 1` 或最大单用户占比 `D >= 80%` 标为 `single_user_loop`（权重 `×0.20`）；`rescued_ratio >= 80%` 标为救回型供给风险（用户体验热度 `×0.55`，但在「供给风险榜」独立置顶）。

### 4.2 订阅额度断崖评分（满分 100）
- 断崖突变（`p_base <= 10%`, `p_now >= 60%`, 跃升 `>= 50%`, `N_base >= 60`, `N_now >= 15`, `U_now >= 3`）：25 分
- 消耗逼近历史可信上限（85%–115%，需 ≥5 个已确认有效样本）：25 分
- 同模型其他供应商正常（≥2 家各 `N >= 10` 且失败率 `<= 10%`）：15 分
- 同订阅池其他模型同步异常（≥2 个模型各 `N >= 8` 且失败率 `>= 50%`）：10 分
- 额度兼容错误占比 `>= 60%`（402/429/quota 模板或已登记 5xx 订阅限额特征）：10 分
- 周期恢复记忆（最近 ≥3 次已确认恢复中 ≥80% 落在预测重置点 ±15m）：10 分
- 人工订阅画像标注：5 分
- 门禁：`>= 75` 且满足断崖 + 兼容证据 +（历史接近 / 周期记忆 / 人工画像之一）→ `suspected_subscription_exhaustion`；`55–74` → `possible_quota_pressure`。

### 4.3 30 天稳健额度校准（抗污染）
- 仅采纳人工核实为 `confirmed_quota`、覆盖率 `>= 95%`、未知成本 `<= 5%`、无并发代理/认证/大面积故障的样本。`upstream_outage`、`false_positive` 和未核实样本权重恒为 0。
- 对 30 天有效样本计算中位数 `m` 与 `MAD`，剔除 `|X_i - m| > 3 * max(1.4826*MAD, 0.05*m)` 的离群点，按 `w_i = 2^(-age_days/14)` 求加权中位数。
- 偏差超过现有可信上限 `20%` 时进入隔离区，连续 3 个独立周期确认后才切换基线版本；撤销反馈可从原始样本全量重算。

## 5. 双后端存储与 `/status` 物理隔离

- **SQLite（默认，Docker Compose 开箱即用）**：`modernc.org/sqlite`（零 CGO），WAL 模式 + `busy_timeout=5000` + `synchronous=FULL` + 单 writer 连接 / 4 reader 连接（`query_only=ON`）。
- **PostgreSQL（可选，K8s/HA）**：`github.com/jackc/pgx/v5/stdlib`，共享仓储契约，方言 SQL 独立隔离。
- **公开状态页隔离**：`--role=internal` 经防抖状态机生成 `PublicSnapshot`（仅含公开模型目录映射名、健康灯、24h/30d 聚合块、人工公告），通过临时文件 + `fsync` + 原子 `rename` 落盘；`--role=public` 进程仅只读加载该快照到 `atomic.Pointer`，独立判断 `ValidUntil` 新鲜度，提供 `ETag/304`、`Cache-Control` 与有界内存 IP/全局限流。

## 6. 二期预留与 SreNautix 松耦合联动

- **外部舆情预留（Phase 2）**：现象契约中预留只读 `external_signals[]`（按 `entity_kind + entity_id + window` 索引），外部信号最多提供 `+10` 辅助置信增益，绝不单独升为 `confirmed`、绝不触发公共状态页变红、绝不进入额度校准样本。
- **SreNautix `generic-webhook` 对接**：通过有序 per-episode Outbox 投递严格 `firing` / `resolved` 载荷，保持同一 episode 的 `labels` 与 `starts_at` 恒定以保证 SreNautix 指纹稳定，并检查 `200` / `202` 返回状态。
