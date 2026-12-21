# 协调器对话与代理管理

**协调器对话（`M`，`AgentChatOverlay`）** 是 Vernier 编排并行 AI 编程代理的控制平面（[ADR-0025](/adr/ADR-0025)），而班次分析、`Review Fatigue` 与 `Hedwig` 校准位于独立的 **今日班次（`S`，`TodayShiftOverlay`）** 浮层。你可以直接与 Chief 协调器沟通、在输入框上方的**实时代理坞栏（`ChatLiveAgentsDock`）** 中查看 `Wave Plan Preview` 与运行日志，并通过全局**设置**集中管理规则，同时严格保留 **A0–A4** 关卡、`PreToolUse`、`test-guard` 与 `ACP · Gatekeeper`。

完整设计详见 [ADR-0021](/adr/ADR-0021)、[ADR-0029](/adr/ADR-0029)、[ADR-0035](/adr/ADR-0035)、[ADR-0038](/adr/ADR-0038)、[ADR-0041](/adr/ADR-0041)、[ADR-0042](/adr/ADR-0042)、[ADR-0043](/adr/ADR-0043) 与 [核心概念（EN）](/concepts/overview)。

## 协调器对话（`M`）与今日班次（`S`）

在 Sliding Desk 任意位置按 **`M`** 打开**协调器对话（`AgentChatOverlay`）**，按 **`S`** 打开 **`TodayShiftOverlay`**（[详见](/zh/guide/sliding-desk)）：

- **实时流式回复与即时 Stop：** 回复实时流式输出且刷新后可续接；点击 **Stop** 立即终止进程并保留已生成的部分内容。
- **底部实时代理坞栏（`ChatLiveAgentsDock`）与 `Wave Plan Preview`（[ADR-0035](/adr/ADR-0035)）：** 统一展示协调器派发与终端手动运行（`vrn agent start`），支持内联日志与一键启动。基于 `POST /api/waves/plan` 的交互式 **`Wave Plan Preview`** 在启动前预览确定性 **DAG 分层**（`Layer 1 -> Layer 2`）、路径碰撞（`exact` / `nested` / `glob`）、高耦合时的串行执行建议，以及可折叠的 **`Shared Convention Block`** 预览。
- **会话侧栏与全局设置：** 左侧按日分组并支持检索；顶部栏全局**设置**汇总**控制**、**运行器**（支持 `acp` / **`ACP · Gatekeeper`**）与**日志**。

## MWIS 调度、`BatchMergeDialog`、`BisectBatch` 与 `mergiraf`

- **MWIS 波次调度与 DAG 分层（[ADR-0035](/adr/ADR-0035)）：** 计算兼容部分（`schedule.compatible`）、精确等待原因（`schedule.waiting`）与无冲突 DAG 层；PostgreSQL 17 部分唯一索引（`coordinator_dispatch_active_uniq`）防止同一 `(task_key, part_key)` 重复并发运行。
- **带 BLRD 预览的 `BatchMergeDialog`、`BisectBatch` 与 `mergiraf`（[ADR-0038](/adr/ADR-0038)、[ADR-0041](/adr/ADR-0041)、[ADR-0043](/adr/ADR-0043)）：**
  - **BLRD 风险规划（`POST /api/git/merge-batch/plan`）：** 评估合并批次风险并自动拆分为安全子批次（默认聚焦确认按钮：`Enter` 确认，`Esc` 取消）。
  - **`O(log N)` 二分定位（`BisectBatch`）：** 批次验证失败时，在严格保证不变量 **`probe(Passed) == true`** 的前提下以 `O(log N)` 定位问题分支，仅合入通过验证的分支。
  - **结构化三方合并（`mergiraf`，可选启用）：** 设置 `VRN_STRUCTURAL_MERGE=1` 后，在 AST 层合并语法独立的改动，并再次执行强制 `A0` 检查。

## 派发模式、控制级别 `A0..A4` 与 `Hedwig` 校准

| 模式 | 行为说明 | 适用场景 |
| :--- | :--- | :--- |
| **`suggest`** *（默认）* | 计算最优波次及 `Wave Plan Preview`，仅在操作员点击坞栏按钮后启动代理。 | 日常开发，对每一波次保持完全手工控制。 |
| **`armed`** | 在 `max_parallel` 与 `wave_budget` 内自动启动兼容部分；预算耗尽或 `FailFastBreaker` 触发时明确提示原因并暂停。 | 批量推进已就绪的独立任务。 |
| **`paused`** | 暂停所有新调度，熔断触发时在设置中显示原因与重置按钮。 | 手动暂停、**Stop All** 紧急止损或故障排查。 |

**`Control Level A0..A4`**（[ADR-0029](/adr/ADR-0029)）与 **`Hedwig`**（[ADR-0043](/adr/ADR-0043)）原则：

- **`A0` 至 `A4`：** 确定性 **A0** 机器检查（`Evaluator`、`test-guard`、`reflexion`、`erosion`）以及一键 **Override / Veto / Undo** 在任何级别均始终强制生效。
- **12 小时动态校准 `Hedwig` 与 Anti-Rubber-Stamp Guard：** 位于 `TodayShiftOverlay`（`S`），按 12 小时滑动窗口校准 `A0–A4` 信任度，并**严格禁止对 `A3`、高风险变更或在检测到 `Review Fatigue` 时启用自动委托**。

## 三环协调器、实时 ACP 运行器与 `Gatekeeper`

- **三环隔离（[ADR-0021](/adr/ADR-0021)）：** **Loop 1**（0 工具权限隔离收件）清洗外部输入；**Loop 2** 生成可编辑 **Action Cards**；**Loop 3** 在服务端校验 `expected_state_digest` 与 `EvaluateControlGate` 后于 `.worktrees/` 中执行。
- **实时 ACP 运行器与 `Gatekeeper`（[ADR-0042](/adr/ADR-0042)）：** 除 `codex`、`claude`、`agy` 外，**设置 -> 运行器**支持选择 **`acp`** 配置（展示 **`ACP · Gatekeeper`** 徽章），在运行时强制执行**写入时 `AllowedPaths` 校验**、**只读 MCP** 及防止死循环的 **`LoopDetector`**。
- **严格安全边界：** `/api/coordinator/*` 与 `/api/runners/*` 对代理身份一律返回 `403 Forbidden`；工作进程仅接收白名单环境变量，彻底剥离操作员令牌与绕过钩子变量。

## 相关文档

- [快速开始](/zh/guide/getting-started)
- [Sliding Desk 与工作空间](/zh/guide/sliding-desk)
- [外部信号与隔离区（EN）](/guide/external-signals) · [下载与发布（EN）](/guide/downloads)
- [C4 架构](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)
