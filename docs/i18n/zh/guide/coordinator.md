# 内置协调器与指挥部 (HQ)

**HQ**（`vrn-desk` 内置协调器）是 Vernier 用于编排并行 AI 编程代理的控制平面。你无需在多个终端标签页间手工切换或担心 `git worktree` 写入冲突，可在单一工作台中调度无冲突波次、管理 CLI 运行器配置与波次预算，同时完整保留所有 **L0–L4** 审批关卡、`PreToolUse` 钩子与 `test-guard` 不变量。

完整设计详见 [ADR-0021](/adr/ADR-0021) 与 [核心概念（EN）](/concepts/overview)。

## 确定性 MWIS 并行波次调度

协调器核心采用确定性 **MWIS**（最大权独立集，`internal/schedule`）算法，在每次有效修订变更后重新计算可执行波次：

1. **兼容任务部分（`schedule.compatible`）：** 已通过 **L2** 计划审批，且 `allowed_paths` 彼此互不相交、也与当前运行中的任务无交集的多个部分。
2. **等待列表（`schedule.waiting`）：** 暂不可启动的部分及其精确阻塞原因（写入路径冲突、前置依赖 `R1 -> R2` 未完成、存在未决 **L3** 升级或计划未批准）。
3. **数据库级并发唯一性：** PostgreSQL 17 的部分唯一索引（`coordinator_dispatch_active_uniq`）确保同一 `(task_key, part_key)` 绝不会出现两个并发活动调度。

## 三种协调模式

可在顶部栏或 **HQ** 面板中随时切换：

| 模式 | 行为说明 | 适用场景 |
| :--- | :--- | :--- |
| **`suggest`**（默认） | 计算最优 MWIS 波次并展示建议栏，仅在开发者显式点击 **Launch** 后启动代理进程。 | 日常开发，对每一波次保持完全手工控制。 |
| **`armed`** | 在 `max_parallel` 与 `wave_budget` 限额内自动启动低风险兼容部分；预算耗尽或 `FailFastBreaker` 触发时自动暂停。**L1–L4** 决策与高风险 Action Cards 永不自动执行。 | 批量推进已审批、互不冲突的独立任务。 |
| **`paused`** | 暂停所有新调度。若因熔断器触发而暂停，HQ 会明确显示原因并提供重置控件。 | 手动暂停、**Stop All** 紧急止损或故障排查。 |

## 三环 Chief 协调器与隔离收件通道

基于 [ADR-0021](/adr/ADR-0021)，Vernier 将不可信外部输入与特权编排解耦为三个严格隔离的环路：

1. **Loop 1 — 隔离收件通道（Quarantined Intake Spoke，0 工具权限）：** 以零工具访问权限处理来自 `.eml`、Jira、MCP 与外部备注的原始不可信文本，将其清洗为结构化 `IntakeBrief`，防止提示词注入进入核心决策上下文。
2. **Loop 2 — 事件合并器与 Chief 协调器：** 按 `P0..P3` 优先级合并高频 SSE 事件流，在 `10–18%` 的人工介入预算内按需唤醒，并生成可编辑的 **Action Cards**（如 `dispatch_batch`、`plan_proposal`、`triage_intake`、`unblock_conflict`、`recovery_action`、`escalation_l3`）；高风险卡片同时附带对比替代方案。
3. **Loop 3 — 确定性执行平面：** 批准 Action Card 时校验 `expected_state_digest`（状态过期返回 `409 Conflict`），随后交由确定性监督器在独立 `.worktrees/` 与 `-pgid` 进程组中执行。

## CLI 运行器与安全边界

- **内置运行器预设：** 开箱支持 `codex`、`claude` 与 `agy`，可在 HQ 中自动探测本机 CLI、执行 Dry-Run 检查并实时查看流式日志。
- **仅限操作员权限：** 所有 `/api/coordinator/*` 与 `/api/runners/*` 接口对 `agent` 和 `connector` 身份一律返回 `403 Forbidden`，代理无法自行提权或拉起兄弟进程。
- **环境变量净化与故障保护：** 子进程仅获得白名单环境变量，物理剥离 `VRN_OPERATOR_TOKEN`、`VRN_CONNECTOR_TOKEN` 及绕过钩子的变量；看门狗负责标记停滞进程，`FailFastBreaker` 在级联失败消耗过多令牌前及时熔断。

## 相关文档

- [快速开始](/zh/guide/getting-started)
- [Sliding Desk 与四个核心空间](/zh/guide/sliding-desk)
- [外部信号与隔离区（EN）](/guide/external-signals) · [下载与发布（EN）](/guide/downloads)
- [C4 架构](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)
