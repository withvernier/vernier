# Sliding Desk 与工作空间

**Sliding Desk**（`http://127.0.0.1:8791/`）是 Vernier 的本地决策工作台。它摒弃传统侧边栏与杂乱的浏览器标签页，让任务、Git 差异、计划、ADR 与 C4 组件从左到右以滑动卡片展开，并以带编号的竖向书脊保留完整阅读轨迹。界面内置 **12 套自适应 OKLCH 主题**（5 套浅色 + 7 套深色，WCAG AA+）与 **9 种语言**。

架构背景参见 [核心概念（EN）](/concepts/overview)、[ADR-0014](/adr/ADR-0014)、[ADR-0015](/adr/ADR-0015)、[ADR-0025](/adr/ADR-0025)、[ADR-0029](/adr/ADR-0029) 与 [ADR-0045](/adr/ADR-0045)。

## 工作空间、「今日班次」与原生搜索

无需丢失当前打开的卡片链路，即可在各工作空间、**今日班次（`S`）**、macOS 原生 Spotlight 与信息流过滤之间自由切换：

| 空间 / 浮层 | 核心职责 | 打开方式 |
| :--- | :--- | :--- |
| **Desk（工作台）** | 水平滑动卡片链（信息流、任务、差异、计划、ADR、C4），配有固定锚点与右侧 **Links** 关联栏 | 默认画布（`H` 聚焦信息流，`O` 打开 Exposé） |
| **协调器对话** *（`AgentChatOverlay`）* | 与 Chief 协调器实时对话、含 `Wave Plan Preview` 的实时代理坞栏（`ChatLiveAgentsDock`）、会话侧栏与全局设置（详见 [协调器对话](/zh/guide/coordinator)） | `M` |
| **今日班次** *（`TodayShiftOverlay`）* | 班次并行度与提交曲线、`Review Fatigue`（`TodayShiftOversight`）、`Hedwig` 校准及支持一键建任务的**班次主要摩擦源**（`TodayShiftFriction`） | `S` |
| **Knowledge** *（`KnowledgeOverlay`）* | OpenSpec 规范目录、**16 项系统不变量 `INV-001..INV-016`** 实时卡片（[ADR-0044](/adr/ADR-0044)）、ADR 决策库、交互式 C4 架构图与上下文分区 | `B` |
| **Graph** *（`GraphOverlay` / RealityGraph）* | `Working-Set Dual Projection`（[ADR-0045](/adr/ADR-0045)）、内置 `Code Pin` 的右侧 `Node Inspector`（`340 px`）、浮动 HUD 与 `Kind Lens` | `G` |
| **搜索（Spotlight / 信息流 / CLI）** | macOS 原生 Spotlight（任务、文档、代码、命令）、信息流过滤 `/` 与 `vrn agent search` | `⌃⌥Space` / `⌥⌘K`（macOS）、`/`（信息流过滤） |

## 原生 Spotlight、OKLCH 主题与全局设置

- **macOS 原生 Spotlight、信息流过滤与 CLI：** 在 macOS 上通过 `⌃⌥Space` / `⌥⌘K` 呼出基于 PostgreSQL 17（[ADR-0026](/adr/ADR-0026)）的原生 Spotlight，支持 `#`（任务）、`@`（文档）、`/`（代码）、`>`（命令）；浏览器中用 `/` 过滤信息流，命令行用 `vrn agent search`。
- **全局设置、12 套主题与对话框焦点：** 顶部栏集中了控制级别切换器（`A0 | A1 | A2 | A3 | A4`）、全局**设置**（**控制**、**运行器**、**日志**）与 **12 套自适应 OKLCH 主题**（5 浅色 + 7 深色，WCAG AA+）。`DeskApproveDialog` 与 `BatchMergeDialog` 默认聚焦确认按钮（`Enter` 确认，`Esc` 取消）。

## 任务卡片、`DiffSheet` 与无交叉流向连线

- **层次清晰的任务卡片：** 任务描述下方通过五张可折叠中性卡片收纳全部状态：**计划**、**结果**、**检查与日志**、**变更文件**与**历史记录**。
- **结构化 `DiffSheet`（[ADR-0034](/adr/ADR-0034)、[ADR-0036](/adr/ADR-0036)）：**
  - **Architectural Flow Order：** 按 `contracts -> domain -> adapters -> tests -> other` 的架构阅读顺序排列文件，并自动隐藏生成类噪声文件。
  - **`Intent vs. Diff Drift` 横幅与快速筛选：** 将批准计划的路径与实际差异对比，提供一键筛选芯片（**`全部`**、**`计划外`**、**`高风险`**、**`仅代码`**、**`存活变异体`**）。
  - **键盘切文件与存活变异体高亮：** 在 `DiffSheet` 中按 **`[`** / **`]`** 切换可见文件；触发 `l4_mutation_failed` 时展示变异分数摘要，并在 diff 行内逐行高亮存活变异体。
- **无交叉弧线的流向连线：** 通过书脊（`1`-`6`）或拖拽重排卡片时，卡片间的关联连线保持清晰且平滑跟随。

## 今日班次（`S`，`TodayShiftOverlay`）

按 **`S`** 打开独立于协调器对话（`M`）的 **`TodayShiftOverlay`**：

- **并行度与提交图表：** 直观呈现班次内的代理并行曲线与进入 `main` 的已验证提交节奏。
- **`Review Fatigue`（`TodayShiftOversight`）与 `Hedwig` 校准（[ADR-0043](/adr/ADR-0043)）：** 监测评审疲劳，并将 12 小时 `A0–A4` 动态校准放置在 `TodayShiftOverlay` 内而非顶部栏。
- **班次主要摩擦源（`TodayShiftFriction`）：** 按类别与 C4 组件归集反复退回、`A0` 失败与路径冲突，支持一键**创建任务**跟进治理。

## 信息流、`KnowledgeOverlay`（`B`）、`C4NodeSheet` 与 `GraphOverlay`（`G`）

- **信息流、固定锚点与 Collision Radar：** **Stream** 清晰划分 **Awaiting Decision**、**External Signals**（含 `Git · main`）与 **Recently in main**；1 号锚点永不被驱逐，右侧 **Links** 栏通过 `defaultLensForNode` 自动选择视角并将 `!= Divergences`（[ADR-0016](/adr/ADR-0016)）置顶。
- **16 项系统不变量实时卡片（`INV-001..INV-016`，[ADR-0044](/adr/ADR-0044)）：** `KnowledgeOverlay`（`B`）与 `C4NodeSheet` 展示全部 16 项不变量的实时状态，支持点击直达对应校验测试文件与 OpenSpec 规范。
- **`GraphOverlay`（`G`，[ADR-0045](/adr/ADR-0045)）：**
  - **`Working-Set Dual Projection`：** 默认聚焦当前活跃工作，展示隐藏节点计数器；无活跃种子时呈现诚实的空状态，可一键切至全图。
  - **右侧 `Node Inspector`（`340 px`）与浮动 HUD：** 单击节点打开含内置 **`Code Pin`（`PinnedCodeExcerpt`）** 的检查器；支持 `drag-to-pan`、`Cmd/Ctrl+wheel` 缩放、浮动 HUD（`Zoom/Fit/Legend`）、`defaultLensForNode` + **`Kind Lens`**，以及 `V` 键切换 **Desk Horizon** / **Layer Map**。

## 统一累积控制级别（`Control Level A0..A4`）

控制级别采用统一累积标尺 **A0..A4**（[ADR-0029](/adr/ADR-0029)），确定性 **A0** 机器检查（`Evaluator`、`tree_sha`、`PreToolUse`、密钥扫描、`test-guard`、`reflexion`、`erosion`）在**任意级别下始终强制执行**。

| 级别 | 职责与累积委托范围 |
| :--- | :--- |
| **A0** *（默认）* | 仅自动执行确定性机器检查；**A1–A4** 的全部决策均由操作员人工审批。 |
| **A1** | 将常规澄清提问（`vrn agent ask`）与低风险内部提案经服务端校验后委托给 Chief 协调器，支持一键覆写（Override）。**A2–A4** 仍由操作员负责。 |
| **A2** | 在 **A1** 基础上增加计划审批与 **A0** 全部通过的低风险提交（`<= 350 LOC`）自动验收。**A3** 与 **A4** 仍归操作员掌控。 |
| **A3** | 操作员显式选择 **A3** 时同时委托 **A3** 关卡（关键决策、高风险差异、受保护边界、`> 350 LOC`、IFC 污点与隔离输入），保留强制 **A0** 与一键覆写；**A4** 合并仍归操作员。 |
| **A4** | 在 **A3** 基础上增加向 `main` 的本地 Git 合并，受强制 **A0**、干净目标分支、否决窗口与一键撤销（Undo）保护。 |

常用快捷键：`⌃⌥Space` / `⌥⌘K`（Spotlight）、`/`（信息流过滤）、`M`（协调器对话）、`S`（今日班次）、`B`（Knowledge）、`G`（Graph）、`[` / `]`（切换卡片或 `DiffSheet` 内文件）、`P`（计划）、`D`（差异）、`A`（批准）、`R`（退回）、`T`（主题）、`Esc`（退出浮层）。

## 相关文档

- [快速开始](/zh/guide/getting-started)
- [协调器对话与代理管理](/zh/guide/coordinator)
- [下载与发布（EN）](/guide/downloads) · [C4 架构](/architecture/) · [OpenSpec](/specs/) · [ADR 决策](/adr/) · [GitHub](https://github.com/withvernier/vernier)
