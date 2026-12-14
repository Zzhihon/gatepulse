# GatePulse 项目契约

本文件定义 `Zzhihon/gatepulse` 的版本管理、开发验证与发布纪律。

## 版本与发布管理（双轨制）

1. **日常迭代走 `main` 分支 `sha-<short7>` 滚动发布（不升版本号、不打 Tag）**
   - 日常 UI 调整、指标完善、缺陷修复直接提交推送到 `main`，**禁止每次改动都创建新的 `v0.x.0` / `v0.x.y` Git Tag**。
   - 推送 `main` 会触发 `.github/workflows/ci-release.yml` 单架构 `linux/amd64` 快速通道，产出不可变镜像 `ghcr.io/zzhihon/gatepulse:sha-<7位commit>@sha256:<digest>`；当配置 `CCHP_OPS_DISPATCH_TOKEN` 后自动通过 `repository_dispatch` 通知 `CCH-HQ/cchp-k8s-ops` 更新 `platform/gatepulse/app/kustomization.yaml` 并由 Argo CD 自动收敛。
2. **SemVer Tag（`vX.Y.Z`）仅用于正式里程碑发版**
   - 仅在用户明确要求发布正式版，或阶段性完整功能稳定、准备面向开源用户产出多架构镜像（`linux/amd64,linux/arm64`）与 Release Notes 时手动创建。
   - 递增纪律：修复与小优化递增 patch（`v0.3.1`）；新增完整功能模块或重大架构演进递增 minor（`v0.4.0`）；严禁短时间内连续消耗 minor 版本号。
3. **高频 UI 调优先用 50ms 本地热更新**
   - 调整前端排版与图表时优先运行 `make dev-live`（`scripts/dev-live.sh`），经只读端口转发连接线上真实 API 实现毫秒级热刷新，定稿后再推送 `main` 上线。

## 本地验证与安全底线

- 提交前至少完成：
  - `cd web && pnpm typecheck && pnpm build`
  - `GOTOOLCHAIN=local go vet ./...`
  - `GOTOOLCHAIN=local go test -race -count=1 ./...`
  - `git diff --check`
- 严禁将明文密钥、API Key、数据库密码或 `config.local.yaml` 提交进仓库或输出到日志。
- Conventional Commits 提交信息，不附加 `Co-Authored-By` 或 `Signed-off-by` 尾注。
