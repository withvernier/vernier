# Chat-First Coordinator and Agent Management

In Vernier, live AI agent orchestration lives in **Coordinator Chat (`M`, `AgentChatOverlay`)** ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)), while shift analytics, `Review Fatigue`, and `Hedwig` calibration live in the separate **Today -- Shift (`S`, `TodayShiftOverlay`)** overlay. Instead of juggling terminal tabs or manually checking for overlapping file edits across branches, you talk with the Chief Coordinator, switch threads in the day-grouped session rail, monitor every active worker and visual `Wave Plan Preview` in the **bottom collapsible live agents dock (`ChatLiveAgentsDock`)** right above the message box, and adjust policies in the top-bar **Settings** dialog -- while mandatory **A0** machine checks, **A0-A4** gates, lifecycle hooks, test protection, and write-time `ACP · Gatekeeper` checks stay enforced.

For the underlying three-loop architecture, zero-tool quarantined intake, wave scheduling, and safe batch merging, see [Concepts: Three-Loop Coordinator Agent](../concepts/coordinator-agent.md), [ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md), [ADR-0035](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0038](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md), [ADR-0042](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md), and [ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md).

---

## Inside Coordinator Chat (`M`) and Today Shift (`S`)

Press **`M`** anywhere in Sliding Desk to open **Coordinator Chat (`AgentChatOverlay`)**. Press **`S`** for **`TodayShiftOverlay`** (shift concurrency and commit timeline, `Review Fatigue`, `Hedwig` calibration, and Top Shift Friction Sources; [details](sliding-desk.md)).

Coordinator Chat brings orchestration together in three calm layers:

### 1. Live Conversation and Session Rail

- **Day-grouped session rail with auto-titles and search:** Conversations are grouped by day (**Today / Yesterday / date**), each new session receives an automatic title derived from your first prompt, and built-in search filters past threads quickly.
- **Streaming replies that survive reconnects:** Responses stream in real time and pick up cleanly after a page reload or brief network hiccup. Reasoning steps and read-only lookups tuck neatly above the clean Markdown answer.
- **Instant Stop button:** Stopping an active reply terminates the running process immediately and **keeps whatever partial answer was already generated** in your chat history.
- **Inline decision cards:** Wave launch proposals, draft plans, incoming signal triage, conflict resolutions, and delegated approvals appear directly in the conversation. If a card cannot be applied, it explains why clearly, and delegated actions include 1-click **Override / Veto / Undo** controls.

### 2. Bottom Collapsible Live Agents Dock (`ChatLiveAgentsDock`) and `Wave Plan Preview`

Right above the chat composer sits a collapsible **live agents dock (`ChatLiveAgentsDock`)**:

- **Zero clutter when idle:** When no agents are running and no waves are queued, the dock collapses cleanly out of the way.
- **Every run in one place:** Shows both Coordinator-launched workers and external runs started manually from your terminal (`vrn agent start`), with live timers, status, and a per-worker stop button.
- **Inline logs without switching views:** Click any worker row to expand its live log stream inside the dock, with a 1-click jump straight to its task sheet.
- **Visual `Wave Plan Preview` ([ADR-0035](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md)):** An interactive panel inside `ChatLiveAgentsDock` backed by `POST /api/waves/plan` previews deterministic **DAG layers** (`Layer 1 -> Layer 2`) before launch, highlights path collisions (`exact` / `nested` / `glob`), recommends **sequential execution** when overlap or package coupling is high, and offers a collapsible preview of the canonical **`Shared Convention Block`** (shared path-ownership table and cross-worker isolation rules optimized for prompt prefix caching).
- **1-click wave launch:** Once the plan looks clean in `Wave Plan Preview`, launch the entire wave or individual parts on your chosen runner profile in one click.

### 3. Global Settings Dialog (Top Bar)

Policy controls and diagnostics live in the global **Settings** dialog opened from the top bar from any workspace (three tabs -- **Coordinator**, **Runners**, and **Journal**):

- **Coordinator (Control):** Choose your cumulative Control Level (**`A0 | A1 | A2 | A3 | A4`**), merge veto window, and trust calibration summary; pick a dispatch mode (`paused` / `suggest` / `armed`), parallel run limit, wave budget, default runner profile, safety pause status/reset, and the **Stop All** emergency halt button.
- **Runners:** Auto-detects installed CLI agents (`codex`, `claude`, `agy`), supports live **ACP runner profiles** (select `acp`, shown with the **`ACP · Gatekeeper`** badge), checks hook readiness, runs **Dry-run** to verify binary availability and version, and saves local runner configuration safely.
- **Journal:** Chronological history of Chief turns, delegated decisions, safety pauses, and recent launches.

---

## How the Parallel Wave Scheduler and `Wave Plan Preview` Work

After every meaningful project update, the parallel wave scheduler (MWIS + `POST /api/waves/plan`, [ADR-0035](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md)) calculates which tasks can safely run side by side:

1. **Ready for parallel execution:** Task parts with an approved **A2** plan whose allowed write paths do not overlap with each other or with any currently running agent (including manual terminal runs).
2. **DAG layers and collision diagnostics (`exact` / `nested` / `glob`):** Whenever paths collide directly, by nesting, or via glob patterns, `Wave Plan Preview` decomposes workers into conflict-free sequential DAG layers (`Layer 1 -> Layer 2`) and flags when sequential execution is safer than parallel fan-out.
3. **Waiting parts and duplicate-run protection:** Blocked parts report their exact waiting reason (path overlap, unfinished `R1 -> R2` dependency, open **A3** decision, or unapproved plan), while a database-level lock guarantees two workers can never run on the same task part simultaneously.

```mermaid
flowchart TB
    STATE["PostgreSQL 17 & Git State"] --> SCHED["Parallel Wave Scheduler & POST /api/waves/plan"]
    SCHED -->|"DAG layers, collisions & Shared Convention Block"| DOCK["ChatLiveAgentsDock + Wave Plan Preview (1-click launch)"]
    SCHED -->|"Exact waiting reasons"| CHAT["Coordinator Chat (M) & Global Settings"]
    DOCK -->|"suggest: operator click / armed: auto within wave budget"| SUP["Worker Supervisor (isolated worktree & clean env)"]
    SUP --> WORKERS["CLI Workers (codex / claude / agy) & ACP · Gatekeeper"]
    WORKERS -->|"LoopDetector, stall detection & safety pause"| AUDIT["Inline Logs, A2 Acceptance & BatchMergeDialog"]
```

---

## Safe Batch Merging (`BatchMergeDialog`), `BisectBatch`, and `mergiraf`

When multiple task branches are ready to land together, **`BatchMergeDialog`** combines risk-aware planning, logarithmic culprit isolation, and optional structural merging ([ADR-0038](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md), [ADR-0041](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md), [ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)):

- **BLRD preview and safe sub-batches (`POST /api/git/merge-batch/plan`):** Before merging, the dialog requests a Batch-Level Risk Decomposition (BLRD) plan that scores merge risk and splits risky sets into safe sub-batches. Initial focus lands on the confirm button (`Enter` confirms, `Esc` cancels).
- **`O(log N)` culprit bisection (`BisectBatch`):** If a combined batch probe fails, Vernier neither discards the whole batch blindly nor tests every branch linearly. Deterministic `BisectBatch` isolates failing branches in `O(log N)` steps while preserving the strict invariant **`probe(Passed) == true`** -- every branch that lands in `main` is backed by a verified green probe.
- **Opt-in structural 3-way merge (`mergiraf`):** Setting **`VRN_STRUCTURAL_MERGE=1`** (with `mergiraf` installed) enables AST-aware structural 3-way merging for syntactically independent edits (such as adjacent imports or functions), followed by mandatory `A0` verification.

---

## Dispatch Modes, Control Level A0-A4, and `Hedwig` Calibration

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

### Dynamic `Hedwig` Calibration and Anti-Rubber-Stamp Guard ([ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md))

To keep delegation grounded in observed reliability and human oversight capacity, Vernier runs **12-hour `Hedwig` calibration** (surfaced inside **`TodayShiftOverlay` via `S`**, keeping the top bar uncluttered):

- **12-hour `A0-A4` calibration:** Tracks operator agreement with Coordinator proposals over a rolling 12-hour window and signals when current delegation is well-calibrated or should step down.
- **Anti-Rubber-Stamp Guard:** Strictly forbids auto-delegation for **`A3` gates**, **high-risk changes**, and whenever **review fatigue (`Review Fatigue`)** is detected. Signs of rubber-stamping block automatic trust elevation and require deliberate human inspection.

> [!IMPORTANT]
> **Mandatory `A0` fail-closed floor:** Deterministic `A0` machine checks (`Evaluator`, `test-guard`, `spec validate`, `reflexion -strict`, `erosion`, `merge_checks`, and a clean target branch) stay enforced at every level, including `A3` and `A4`. At `A0-A2`, gate `A3` remains strictly operator-only; changing `control_level` (`PUT /api/coordinator/autonomy`), `override`, `veto`, and `undo` are strictly operator-only (`403 Forbidden` for agents). Approval gates (**`A0-A4`**) are strictly separate from context depth (**`--tier l0|l1|l2`**).

---

## CLI Runners, Live ACP Runner, and `Gatekeeper`

Three CLI coding agents work out of the box (**`codex`**, **`claude`**, and **`agy`**), alongside the live **ACP runner** ([ADR-0042](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md)). Verify any installed profile with **Dry-run** inside top-bar **Settings -> Runners**.

### Live ACP Runner and `Gatekeeper` ([ADR-0042](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md))

In **Settings -> Runners**, profiles configured with the **`acp`** transport display the **`ACP · Gatekeeper`** badge and execute through Vernier's live ACP client with runtime enforcement:

- **Write-time `AllowedPaths` enforcement:** Every file write or edit request is intercepted by `Gatekeeper` before touching disk and validated against the run's `AllowedPaths`; out-of-scope writes are rejected immediately.
- **Read-only MCP:** MCP tool calls inside an ACP session are restricted to a read-only perimeter to prevent unreviewed side effects.
- **`LoopDetector`:** Detects repeated tool-call cycles and stagnant error loops, halting stuck runs before they burn token budgets.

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
- [ADR-0035: Shared Convention Block and Wave DAG Scheduling](../../adr/ADR-0035-wave-conventions-and-dag-scheduling.md)
- [ADR-0038: Speculative Batch Bisection (`BisectBatch`) and BLRD](../../adr/ADR-0038-speculative-batch-bisection-and-blrd.md)
- [ADR-0041: Structural 3-Way Merge (`mergiraf`)](../../adr/ADR-0041-structural-threeway-merge-mergiraf.md)
- [ADR-0042: Live ACP Client and Gatekeeper](../../adr/ADR-0042-acp-wave2-client-gatekeeper.md)
- [ADR-0043: Hedwig Calibration and Anti-Rubber-Stamp Guard](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)
- [HTTP API & Security Policy](../../dev/api-and-mcp.md)
