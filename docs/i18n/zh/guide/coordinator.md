# 协调器对话与代理管理

**协调器对话（`M` / `S`）** 是 Vernier 用于编排并行 AI 编程代理的控制平面（[ADR-0025](/adr/ADR-0025)）。你无需在多个终端标签页间手工切换或担心 `git worktree` 写入冲突，可直接与 Chief 协调器沟通、在输入框上方的**实时代理坞栏**中监控每个工作代理，并通过全局**设置**窗口集中调整策略，同时完整保留所有 **A0–A4** 审批关卡、`PreToolUse` 钩子与 `test-guard` 不变量。

完整设计详见 [ADR-0021](/adr/ADR-0021)、[ADR-0029](/adr/ADR-0029) 与 [核心概念（EN）](/concepts/overview)。

## 协调器对话界面（`M` / `S`）

在 Sliding Desk 任意位置按 `M` 或 `S` 即可打开**协调器对话**：

- **实时流式回复与即时 Stop 按钮：** Chief 协调器的回复实时流式输出，即使刷新页面或短暂断连也能平滑续接。点击 **Stop** 会立刻终止当前进程，并将已生成的部分回复完整保留在聊天记录中。
- **输入框上方的可折叠实时代理坞栏：** 统一展示协调器派发的工作代理与终端手工启动的运行任务（`vrn agent start`），支持内联实时日志、单个代理停止与一键波次启动；无运行任务且无待发波次时自动隐藏。
- **按日分组与可检索的会话侧栏：** 左侧会话栏按日期分组整理历史对话，并支持搜索以快速回到任意会话。
- **全局设置窗口（顶部栏设置按钮）：** 将配置收拢到三个标签页——**控制**（控制级别 `A0..A4`、派发模式、并行上限、波次预算、否决窗口与紧急停止 **Stop All**）、**运行器**（自动探测 `codex`、`claude`、`agy`、Dry-Run 校验与钩子状态）以及**日志**（对话轮次、委托决策与安全暂停记录）。

## 确定性 MWIS 并行波次调度

协调器核心采用确定性 **MWIS**（最大权独立集，`internal/schedule`）算法，在每次有效修订变更后重新计算可执行波次：

1. **兼容任务部分（`schedule.compatible`）：** 已通过 **A2** 计划审批，且 `allowed_paths` 彼此互不相交、也与当前运行中的任务无交集的多个部分。
2. **等待列表（`schedule.waiting`）：** 暂不可启动的部分及其精确阻塞原因（写入路径冲突、前置依赖 `R1 -> R2` 未完成、存在未决 **A3** 升级或计划未批准）。
3. **数据库级并发唯一性：** PostgreSQL 17 的部分唯一索引（`coordinator_dispatch_active_uniq`）确保同一 `(task_key, part_key)` 绝不会出现两个并发活动调度。

## 派发模式与累积控制级别（`Control Level A0..A4`）

**派发模式**决定由谁启动工作代理，而累积**控制级别（`A0..A4`）**（[ADR-0029](/adr/ADR-0029)）决定哪些审批关卡可以在服务端校验下自动委托：

| 模式 | 行为说明 | 适用场景 |
| :--- | :--- | :--- |
| **`suggest`** *（默认）* | 计算最优 MWIS 波次并在实时代理坞栏提供一键启动按钮，仅在操作员点击后启动代理进程。 | 日常开发，对每一波次保持完全手工控制。 |
| **`armed`** | 在 `max_parallel` 与 `wave_budget` 限额内自动启动已就绪的兼容部分；预算耗尽或 `FailFastBreaker` 触发时清晰说明原因并暂停。哪些审批关卡自动委托完全遵循操作员选择的**控制级别（`A0..A4`）**。 | 批量推进已准备就绪、互不冲突的独立任务。 |
| **`paused`** | 暂停所有新调度。若因熔断器触发而暂停，全局设置窗口会明确显示原因并提供重置控件。 | 手动暂停、**Stop All** 紧急止损或故障排查。 |

累积标尺 **`Control Level A0..A4`** 原则：

- **`A0`（默认）：** 仅自动执行确定性机器检查；**A1–A4** 全部审批关卡均由操作员人工裁决。
- **`A1..A4`（由操作员显式选择的累积委托）：** 每升高一级都会累积扩展服务端校验下的委托范围（`A1` 澄清提问与低风险内部提案、`A2` 计划审批与绿色验收、`A3` 仅在显式选择 `A3`/`A4` 时开放关键/高风险/受保护边界/污点/隔离关卡、`A4` 带否决窗口的本地 Git 合并）。
- **始终不变的安全底线：** 确定性 **A0** 机器检查（`Evaluator`、`test-guard`、`reflexion`、`erosion`）以及一键 **Override / Veto / Undo** 在任何级别下均始终有效。

## 三环 Chief 协调器与隔离收件通道

基于 [ADR-0021](/adr/ADR-0021)，Vernier 将不可信外部输入与特权编排解耦为三个严格隔离的环路：

1. **Loop 1 — 隔离收件通道（Quarantined Intake Spoke，0 工具权限）：** 以零工具访问权限处理来自 `.eml`、Jira、MCP 与外部备注的原始不可信文本，将其清洗为结构化 `IntakeBrief`，防止提示词注入进入核心决策上下文。
2. **Loop 2 — 事件合并器与 Chief 协调器：** 按 `P0..P3` 优先级合并高频 SSE 事件流，在 `10–18%` 的人工介入预算内按需唤醒，并生成带有可验证依据与对比替代方案的可编辑 **Action Cards**（`dispatch_batch`、`plan_proposal`、`triage_intake`、`unblock_conflict`、`recovery_action`、`escalation_a3`、`gate_decision`）。
3. **Loop 3 — 确定性执行平面：** 批准 Action Card 时校验 `expected_state_digest`（状态过期返回 `409 Conflict`），由服务端 `EvaluateControlGate` 校验全部关卡不变量，随后在独立 `.worktrees/` 与 `-pgid` 进程组中执行工作代理。

## CLI 运行器与安全边界

- **内置运行器预设：** 开箱支持 `codex`、`claude` 与 `agy`，可在全局设置的**运行器**标签页中自动探测本机 CLI、执行 Dry-Run 检查，并在协调器对话的实时代理坞栏中查看流式日志。
- **仅限操作员权限：** 所有 `/api/coordinator/*` 与 `/api/runners/*` 接口对 `agent` 和 `connector` 身份一律返回 `403 Forbidden`，代理无法自行提升控制级别、切入 `armed` 模式或拉起兄弟进程。
- **环境变量净化与故障保护：** 子进程仅获得白名单环境变量，物理剥离 `VRN_OPERATOR_TOKEN`、`VRN_CONNECTOR_TOKEN` 及绕过钩子的变量；看门狗负责标记停滞进程，`FailFastBreaker` 在级联失败消耗过多令牌前及时熔断。

## 相关文档

- [快速开始](/zh/guide/getting-started)
- [Sliding Desk 与四个核心空间](/zh/guide/sliding-desk)
- [外部信号与隔离区（EN）](/guide/external-signals) · [下载与发布（EN）](/guide/downloads)
- [C4 架构](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [ADR-0029](/adr/ADR-0029) · [GitHub](https://github.com/withvernier/vernier)
