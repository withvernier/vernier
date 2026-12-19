# Chat-First Coordinator and Agent Management

In Vernier, live AI agent orchestration lives in **Coordinator Chat (`M` / `S`)** ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)). Instead of juggling terminal tabs or manually checking for overlapping file edits across branches, you talk with the Chief Coordinator, monitor every active worker in the **live agents bar** right above the message box, and adjust policies in **Chat Settings** -- while every **A0-A4** gate, lifecycle hook, and test protection check stays enforced.

For the underlying three-loop architecture, zero-tool quarantined intake, and decision card model, see [Concepts: Three-Loop Coordinator Agent](../concepts/coordinator-agent.md), [ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), and [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md).

---

## Inside Coordinator Chat (`M` / `S`)

Press **`M`** or **`S`** anywhere in Sliding Desk to open **Coordinator Chat**. It brings orchestration together in three calm layers:

### 1. Live Conversation with the Chief Coordinator

- **Streaming replies that survive reconnects:** Responses stream in real time and pick up cleanly after a page reload or brief network hiccup. Reasoning steps and read-only lookups tuck neatly above the clean Markdown answer.
- **Instant Stop button:** Stopping an active reply terminates the running process immediately and **keeps whatever partial answer was already generated** in your chat history.
- **Inline decision cards:** Wave launch proposals, draft plans, incoming signal triage, conflict resolutions, and delegated approvals appear directly in the conversation. If a card cannot be applied, it explains why clearly, and delegated actions include 1-click **Override / Veto / Undo** controls.

### 2. Live Agents Bar in Chat

Right above the chat composer sits a collapsible **live agents bar**:

- **Zero clutter when idle:** When no agents are running and no waves are queued, the bar stays completely hidden.
- **Every run in one place:** Shows both Coordinator-launched workers and external runs started manually from your terminal (`vrn agent start`), with live timers, status, and a per-worker stop button.
- **Inline logs without switching views:** Click any worker row to expand its live log stream inside the bar, with a 1-click jump straight to its task sheet.
- **1-click wave launch:** Whenever the parallel wave scheduler finds non-overlapping parts ready to run, the bar lets you launch the whole wave or individual parts with your preferred CLI runner profile.

### 3. Chat Settings

Less frequent controls live in the slide-over **Chat Settings** panel (three tabs -- **Settings**, **Runners**, and **Journal**):

- **Settings:** Choose your Control Level (**A0-A4**, with **A3** always locked to you), merge veto window, and trust calibration summary; pick a dispatch mode (`paused` / `suggest` / `armed`), parallel run limit, wave budget, default runner profile, safety pause status/reset, and the **Stop All** emergency halt button.
- **Runners:** Auto-detects installed CLI agents (`codex`, `claude`, `agy`), checks hook readiness, runs **Dry-run** to verify binary availability and version, and saves local runner configuration safely.
- **Journal:** Chronological history of Chief turns, delegated decisions, safety pauses, and recent launches.

---

## How the Parallel Wave Scheduler Works

After every meaningful project update, the parallel wave scheduler calculates which tasks can safely run side by side:

1. **Ready for parallel execution:** Task parts with an approved **A2** plan whose allowed write paths do not overlap with each other or with any currently running agent (including manual terminal runs).
2. **Waiting parts:** Parts that cannot start yet, paired with the exact reason -- overlapping write paths with an active run, an unfinished `R1 -> R2` dependency, an open **A3** critical decision, or an unapproved plan.
3. **Duplicate-run protection:** A database-level lock guarantees that two workers can never run on the same task part at the same time.

```mermaid
flowchart TB
    STATE["PostgreSQL 17 & Git State"] --> SCHED["Parallel Wave Scheduler"]
    SCHED -->|"Non-overlapping parts"| DOCK["Live Agents Bar (1-click wave launch)"]
    SCHED -->|"Exact waiting reasons"| CHAT["Coordinator Chat & Chat Settings"]
    DOCK -->|"suggest: operator click / armed: auto within wave budget"| SUP["Worker Supervisor (isolated worktree & clean env)"]
    SUP --> WORKERS["CLI Workers (codex / claude / agy)"]
    WORKERS -->|"Stall detection & safety pause"| AUDIT["Inline Logs & A2 Acceptance"]
```

---

## Dispatch Modes and Control Level A0-A4

The dispatch mode controls *who launches workers*, while the Control Level (**A0-A4**, [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)) controls *how much Vernier can handle on its own*.

### Dispatch Modes (in Chat Settings)

| Mode | Behavior | When to Use |
| :--- | :--- | :--- |
| **`suggest`** *(default)* | Computes the best non-overlapping wave and offers a 1-click launch button in the live agents bar. Nothing starts until you click. | Default daily mode with full manual control over every wave. |
| **`armed`** | Automatically launches prepared, non-overlapping parts within your parallel limit and wave budget. Pauses cleanly and tells you why if the wave budget runs out or the safety pause triggers after repeated failures. | Batch execution of prepared, independent work items. |
| **`paused`** | Suspends all new launches. If triggered by repeated failures, Chat Settings displays the exact cause and a reset button. Proposal cards stay readable for manual triage. | Manual pause, **Stop All** emergency halt, or incident review. |

### Control Level A0-A4

The Control Level switcher in the top bar and Chat Settings lets you choose how much Vernier handles automatically -- while **critical and high-risk changes (A3) always require your approval**:

- **`A0` (default -- full manual review):** Only automated checks and tests run on their own; you approve every clarification, plan, submission, and merge.
- **`A1` (clarifications):** The Coordinator can handle routine clarifications under server-side checks, with 1-click override.
- **`A2` (plans and clean submissions):** Adds automatic acceptance for modest changes that pass 100% of required checks.
- **`A4` (local merge):** Adds automatic merging for verified branches, with a veto window and 1-click Undo.

> [!IMPORTANT]
> **Gate `A3` is never delegated** -- even at level `A4`. High-risk diffs, protected security files, quarantined external signals, and critical escalations always wait for your explicit decision. Approval gates (**`A0-A4`**) are strictly separate from context depth (**`--tier l0|l1|l2`**).

---

## Built-In CLI Runners and Worker Safety

Three CLI coding agents work out of the box: **`codex`**, **`claude`**, and **`agy`**. You can verify any installed runner with **Dry-run** inside Chat Settings.

### Security Boundaries for Workers

- **Strictly operator-controlled:** An AI agent can never raise concurrency, change the Control Level, switch to `armed` mode, or launch sibling workers.
- **Clean environment:** Worker processes receive only basic shell variables and their own task markers; operator tokens, connector credentials, and hook-bypass flags are stripped automatically.
- **Isolated worktrees and failure protection:** Every worker runs in its own Git worktree and isolated process group. Stall detection flags hung runs, and a safety pause after repeated failures stops cascading errors before they waste tokens.

For exact API routes and security policies, see the [HTTP API & MCP Reference](../../dev/api-and-mcp.md).

---

## Related Reading

- [Concepts: Three-Loop Coordinator Agent (Chief of Staff)](../concepts/coordinator-agent.md)
- [Working in Sliding Desk](sliding-desk.md)
- [External Signals and Quarantine](external-signals.md)
- [Research: Coordinator Security and Proactive Agents](../../research/coordinator-security-and-proactive-agents.md)
- [ADR-0021: Chief Coordinator, Quarantined Intake, and Action Cards](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [ADR-0025: Vernier Craft Philosophy -- Chat-First and Honest Form](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)
- [ADR-0029: Approval Gates (A0-A4) and Unified Control Level](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [HTTP API & Security Policy](../../dev/api-and-mcp.md)
