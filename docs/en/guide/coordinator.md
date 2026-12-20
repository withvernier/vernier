# Chat-First Coordinator and Agent Management

In Vernier, live AI agent orchestration lives in **Coordinator Chat (`M` / `S`)** ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)). Instead of juggling terminal tabs or manually checking for overlapping file edits across branches, you talk with the Chief Coordinator, switch threads in the day-grouped session rail, monitor every active worker in the **bottom collapsible live agents dock** right above the message box, and adjust policies in the top-bar **Settings** dialog -- while mandatory **A0** machine checks, **A0-A4** gates, lifecycle hooks, and test protection stay enforced.

For the underlying three-loop architecture, zero-tool quarantined intake, and decision card model, see [Concepts: Three-Loop Coordinator Agent](../concepts/coordinator-agent.md), [ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), and [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md).

---

## Inside Coordinator Chat (`M` / `S`)

Press **`M`** or **`S`** anywhere in Sliding Desk to open **Coordinator Chat**. It brings orchestration together in three calm layers:

### 1. Live Conversation and Session Rail

- **Day-grouped session rail with auto-titles and search:** Conversations are grouped by day (**Today / Yesterday / date**), each new session receives an automatic title derived from your first prompt, and built-in search filters past threads quickly.
- **Streaming replies that survive reconnects:** Responses stream in real time and pick up cleanly after a page reload or brief network hiccup. Reasoning steps and read-only lookups tuck neatly above the clean Markdown answer.
- **Instant Stop button:** Stopping an active reply terminates the running process immediately and **keeps whatever partial answer was already generated** in your chat history.
- **Inline decision cards:** Wave launch proposals, draft plans, incoming signal triage, conflict resolutions, and delegated approvals appear directly in the conversation. If a card cannot be applied, it explains why clearly, and delegated actions include 1-click **Override / Veto / Undo** controls.

### 2. Bottom Collapsible Live Agents Dock

Right above the chat composer sits a collapsible **live agents dock**:

- **Zero clutter when idle:** When no agents are running and no waves are queued, the dock collapses cleanly out of the way.
- **Every run in one place:** Shows both Coordinator-launched workers and external runs started manually from your terminal (`vrn agent start`), with live timers, status, and a per-worker stop button.
- **Inline logs without switching views:** Click any worker row to expand its live log stream inside the dock, with a 1-click jump straight to its task sheet.
- **1-click wave launch:** Whenever the parallel wave scheduler finds non-overlapping parts ready to run, the dock lets you launch the whole wave or individual parts with your preferred CLI runner profile.

### 3. Global Settings Dialog (Top Bar)

Policy controls and diagnostics live in the global **Settings** dialog opened from the top bar from any workspace (three tabs -- **Coordinator**, **Runners**, and **Journal** -- replacing the old chat-only drawer):

- **Coordinator (Control):** Choose your cumulative Control Level (**`A0 | A1 | A2 | A3 | A4`**), merge veto window, and trust calibration summary; pick a dispatch mode (`paused` / `suggest` / `armed`), parallel run limit, wave budget, default runner profile, safety pause status/reset, and the **Stop All** emergency halt button.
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
    SCHED -->|"Non-overlapping parts"| DOCK["Bottom Live Agents Dock (1-click wave launch)"]
    SCHED -->|"Exact waiting reasons"| CHAT["Coordinator Chat & Global Settings"]
    DOCK -->|"suggest: operator click / armed: auto within wave budget"| SUP["Worker Supervisor (isolated worktree & clean env)"]
    SUP --> WORKERS["CLI Workers (codex / claude / agy)"]
    WORKERS -->|"Stall detection & safety pause"| AUDIT["Inline Logs & A2 Acceptance"]
```

---

## Dispatch Modes and Control Level A0-A4

The dispatch mode controls *who launches workers*, while the Control Level (**A0-A4**, [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)) controls *how much Vernier can handle on its own*.

### Dispatch Modes (in Global Settings -> Coordinator)

| Mode | Behavior | When to Use |
| :--- | :--- | :--- |
| **`suggest`** *(default)* | Computes the best non-overlapping wave and offers a 1-click launch button in the live agents dock. Nothing starts until you click. | Default daily mode with full manual control over every wave. |
| **`armed`** | Automatically launches prepared, non-overlapping parts within your parallel limit and wave budget. Pauses cleanly and tells you why if the wave budget runs out or the safety pause triggers after repeated failures. | Batch execution of prepared, independent work items. |
| **`paused`** | Suspends all new launches. If triggered by repeated failures, Global Settings displays the exact cause and a reset button. Proposal cards stay readable for manual triage. | Manual pause, **Stop All** emergency halt, or incident review. |

### Control Level A0-A4

The cumulative **`A0 | A1 | A2 | A3 | A4`** Control Level switcher in the top bar and global Settings separates machine/Coordinator responsibilities from operator authority:

- **`A0` (default -- full manual control):** Only deterministic `A0` machine checks run automatically; the operator approves clarifications, plans, submissions, `A3` escalations, and merges.
- **`A1` (clarifications):** The Coordinator can handle routine clarifications (`A1`) under server-side checks, with 1-click Override.
- **`A2` (plans and clean submissions):** Adds delegation for low/medium-risk plans and green submissions (`<= 350 LOC`, outside protected perimeter, no IFC taint or quarantine) backed by 100% passing `A0` checks. Gate `A3` remains strictly operator-only at `A0-A2`.
- **`A3` (explicit operator opt-in -- `A1 + A2 + A3`):** Delegates `A3` gates as well (critical blockers, high-risk diffs, protected perimeter, `diff > 350 LOC`, IFC taint, quarantined external signals) while keeping `A4` local merges operator-only.
- **`A4` (cumulative `A1 + A2 + A3 + A4`):** Adds local Git merging for verified branches with a veto window and atomic 1-click Undo, requiring clean target branch and passing `merge_checks`.

> [!IMPORTANT]
> **Mandatory `A0` fail-closed floor:** Deterministic `A0` machine checks (`Evaluator`, `test-guard`, `spec validate`, `reflexion -strict`, `erosion`, `merge_checks`, and a clean target branch) stay enforced at every level, including `A3` and `A4`. At `A0-A2`, gate `A3` remains strictly operator-only; changing `control_level` (`PUT /api/coordinator/autonomy`), `override`, `veto`, and `undo` are strictly operator-only (`403 Forbidden` for agents). Approval gates (**`A0-A4`**) are strictly separate from context depth (**`--tier l0|l1|l2`**).

---

## Built-In CLI Runners and Worker Safety

Three CLI coding agents work out of the box: **`codex`**, **`claude`**, and **`agy`**. You can verify any installed runner with **Dry-run** inside top-bar **Settings -> Runners**.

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
