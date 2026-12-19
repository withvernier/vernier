# Sliding Desk 与四个核心空间

**Sliding Desk**（`http://127.0.0.1:8791/`）是 Vernier 的本地决策工作台。它摒弃传统侧边栏与杂乱的浏览器标签页，让任务、Git 差异、计划、ADR 与 C4 组件从左到右以滑动卡片展开，并以带编号的竖向书脊保留完整阅读轨迹。

架构背景参见 [核心概念（EN）](/concepts/overview)、[ADR-0014](/adr/ADR-0014) 与 [ADR-0015](/adr/ADR-0015)。

## Vernier 的四个核心空间

无需丢失当前打开的卡片链路，即可在四个工程空间之间自由切换：

| 空间 | 核心职责 | 打开方式 |
| :--- | :--- | :--- |
| **Desk（工作台）** | 水平滑动卡片链（信息流、任务、差异、计划、ADR、C4），配有固定锚点与右侧 **Links** 关联栏 | 默认画布（`H` 聚焦信息流，`O` 打开 Exposé，`S` 打开 Today） |
| **HQ（指挥部）** | 基于 MWIS 的多代理并行波次编排、`suggest` / `armed` / `paused` 模式、实时日志与 Action Cards | 顶部栏协调器胶囊按钮（详见 [协调器与 HQ](/zh/guide/coordinator)） |
| **Knowledge（知识库）** | 版本化 OpenSpec 规范目录、ADR 决策库、交互式 C4 架构图与混合检索 | `B` |
| **Graph（图谱）** | 覆盖全部 5 层上下文的双透镜实时 **RealityGraph**（`V` 切换视角） | `G` |

## 信息流、固定锚点与右侧关联栏

- **三条诚实车道：** 最左侧的 **Stream** 卡片将动态清晰划分为 **Awaiting Decision**（仅含需要人工响应的 A1–A4 请求）、**External Signals**（处于隔离区的 `.eml`、Jira、外部 AI 备注及 `Git · main` 越界提交）以及 **Recently in main**（已经过 `git_proof` 校验进入目标分支的提交）。
- **固定锚点与书脊：** 1 号卡片作为锚点，在卡片链超过 6 张时永不被驱逐；点击任意书脊或按 `1`–`6` 可快速聚焦与折叠。
- **Collision Radar 冲突雷达：** 右侧 **Links** 关联栏最多展示 7 条高价值关联，并将 `≠ Divergences`（包括并行任务或 `Git · main` 修改同一文件触发的 `concurrent_touch`）置顶呈现。

## 双透镜 RealityGraph（`G`）

按 `G` 展开实时 **RealityGraph**，按 `V` 在两种确定性透镜之间切换（不劫持 `Tab` 键焦点导航）：

1. **Desk Horizon（工作台地平线）：** 默认视角（`<= 20` 节点、`<= 35` 边），以高亮主脊展示当前打开的卡片路径及其 1 跳和 2 跳邻居。
2. **Layer Map（分层图谱）：** 将节点按 5 列确定性排列：`C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠`，避免无序力导向图造成的视觉混乱。

单击节点会将对应卡片附加到工作台右侧并返回画布；`Shift + 单击` 可在不离开图谱的情况下将其加入链路。

## A0–A4 分级审批与本地合并

Vernier 将自动化检查与人类高风险决策严格分层：

| 级别 | 职责与执行方式 |
| :--- | :--- |
| **A0** | 全自动确定性验证：`tree_sha` 一致性、`PreToolUse` 写入边界、密钥扫描、`test-guard` 与只读 `evaluate`。 |
| **A1** | 代理在遇到信息缺失或路径不足时发起澄清提问（`vrn agent ask`）。 |
| **A2** | 开发者审查并批准 OpenSpec 计划（含允许路径与必测场景），随后对照差异与证据逐部分验收结果。 |
| **A3** | 关键架构或契约变更升级，立即暂停受影响的下游任务等待明确裁决。 |
| **A4** | 独立的本地合并动作：验收单部分绝不自动合并，所有部分就绪后由开发者触发 fast-forward 或无接触三方 `git merge-tree` 合并入 `main`。 |

在任务或审查卡片中，可使用快捷键 `P` 打开计划、`D` 查看差异、`A` 批准、`R` 退回修改，`T` 切换明暗主题，`Esc` 退出浮层。

## 相关文档

- [快速开始](/zh/guide/getting-started)
- [内置协调器与指挥部 (HQ)](/zh/guide/coordinator)
- [下载与发布（EN）](/guide/downloads) · [C4 架构](/architecture/) · [OpenSpec](/specs/) · [ADR 决策](/adr/) · [GitHub](https://github.com/withvernier/vernier)
