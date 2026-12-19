# Chat-First Coordinator and Agent Management

In Vernier v0.4.0, live AI agent orchestration centers on **Coordinator Chat (`M` / `S`)** in a **Chat-First** workspace (replacing the legacy HQ header pill and separate dashboard per [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)). Instead of juggling terminal tabs, tracking overlapping `git worktree` paths, or jumping into an admin console, you converse with the Chief Coordinator, inspect every active worker inside the collapsible **`ChatLiveAgentsDock`** above the composer, and tune policies in **`ChatSettingsDrawer`** -- while keeping every **A0-A4** gate, `PreToolUse` hook, and `test-guard` invariant intact.

For the full architectural specification of the three-loop **Chief of Staff Coordinator**, 0-tool Quarantined Intake Spoke, unified Control Level (`A0 | A1 | A2 | A4`, with `A3` permanently operator-only), and `gate_decision` Action Cards, see [Concepts: Three-Loop Coordinator Agent](../concepts/coordinator-agent.md), [ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), and [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md).

---

## The Chat-First Interface (`M` / `S`)

Press **`M`** or **`S`** anywhere in Sliding Desk to open **Coordinator Chat** (`AgentChatOverlay`). It organizes live orchestration into three calm layers:

### 1. Live Chief Coordinator Chat (SSE Streaming and Turn Cancellation)

- **Real-time SSE streaming with `after_seq` reconnect:** Chief turns stream over `GET /api/coordinator/chief/stream` with an `after_seq` cursor so page reloads or brief disconnects resume smoothly without dropping output.
- **Single live response bubble (`ChiefLiveTurnBubble`):** Reasoning steps and read-only tool calls fold into a compact collapsible strip above clean, unescaped streaming Markdown -- zero raw JSON frames and zero static `Turn #N (running)` stubs.
- **Real Stop button:** Calling `POST /api/coordinator/chief/turns/{id}/cancel` terminates the active turn's `-pgid` process group immediately and **preserves the partial reply** in conversation history.
- **Inline Action Cards and `gate_decision`:** Structured cards (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `gate_decision`, `escalation_a3`) render seamlessly inline without heavy borders, surface real `409` server rejection reasons directly on the card, and expose 1-click **Override / Veto / Undo** controls.

### 2. Embedded Collapsible `ChatLiveAgentsDock`

Directly above the chat composer sits **`ChatLiveAgentsDock`**:

- **0 px when idle:** When no workers are running and no compatible waves are queued, the dock collapses cleanly to `0 px`.
- **Unified view of all active runs (`total_active_runs`):** Displays both Coordinator-launched dispatches and external manual terminal runs (**`manual_runs`** started via `vrn agent start`), with live timers, status indicators, and per-worker stop (`-pgid`).
- **Inline logs without leaving chat:** Clicking any worker expands its live log tail (`GET /api/coordinator/dispatches/{id}/logs?tail=...`) right inside the dock alongside a 1-click jump to the task sheet.
- **1-click wave launch:** Whenever the MWIS scheduler finds pairwise disjoint parts (`schedule.compatible`), the dock lets you launch the entire wave or individual parts with your chosen CLI runner profile in one click.

### 3. `ChatSettingsDrawer`

Infrequently changed controls live inside the slide-over **`ChatSettingsDrawer`** (three sections -- **Settings**, **Runners**, and **Journal** -- with `ScrollFade` edges):

- **Settings (`settings`):**
  - **Control Level selector (`control_level`: `A0 | A1 | A2 | A4`)** with an explicit note that **`A3` is permanently locked to the human Operator**, plus `audit_sample_pct`, `merge_veto_seconds`, and read-only trust calibration metrics (`agreement_rate`, `override_rate`, never auto-escalating);
  - dispatch mode toggle **`paused` / `suggest` / `armed`**, bounds for `max_parallel` (`1..32`), `wave_budget` (`1..100`), `default_profile`, `FailFastBreaker` status/reset, and the **Stop All (`POST /api/coordinator/stop-all`)** emergency halt.
- **Runners (`runners`):** Auto-discovers installed CLIs (`codex`, `claude`, `agy`), checks hook readiness, runs **Dry-run** (`POST /api/coordinator/runners/{id}/dry-run`) to verify binary and version, and atomically writes `runners.yaml` (`0600`).
- **Journal (`journal`):** Chronological audit of Chief turns, delegated `autonomy_audit_log` records, breaker pauses, and recent dispatches.

---

## Deterministic MWIS Wave Scheduler

At the core of the Coordinator sits a deterministic **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) scheduler that recomputes eligible work after every meaningful revision change:

1. **Compatible parts (`schedule.compatible`):** Parts with an approved **A2** plan whose `allowed_paths` are pairwise **disjoint** from each other and from every currently active run (including `manual_runs`).
2. **Waiting parts (`schedule.waiting`):** Parts that cannot start yet, paired with an exact diagnostic reason -- overlapping write paths with an active run, an incomplete `R1 -> R2` dependency, an open **A3** critical escalation, or an unapproved plan.
3. **Database-enforced uniqueness:** A partial unique index (`coordinator_dispatch_active_uniq`) in PostgreSQL 17 guarantees that a `(task_key, part_key)` pair can never have two concurrent active dispatches.

```mermaid
flowchart TB
    STATE["PostgreSQL 17 + Git Snapshot"] --> MWIS["MWIS Scheduler (internal/schedule)"]
    MWIS -->|"compatible (disjoint paths)"| DOCK["ChatLiveAgentsDock (1-click wave / suggest)"]
    MWIS -->|"waiting (exact block reason)"| CHAT["Coordinator Chat + ChatSettingsDrawer"]
    DOCK -->|"suggest: operator click / armed: auto within wave_budget"| SUP["DeskCoordinatorSupervisor (worktree + -pgid + scrubbed env)"]
    SUP --> WORKERS["CLI Workers (codex / claude / agy)"]
    WORKERS -->|"watchdog + FailFastBreaker + manual_runs"| AUDIT["Inline Logs in Dock and A2 Acceptance"]
```

---

## Three Dispatch Modes and Control Level A0-A4

The dispatch mode governs *worker launching*, while `control_level` ([ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)) governs *approval-gate delegation*:

### Dispatch Modes (`ChatSettingsDrawer`)

| Mode | Behavior | When to use |
| :--- | :--- | :--- |
| **`suggest`** *(default)* | Computes the optimal MWIS wave and surfaces a 1-click wave launch inside `ChatLiveAgentsDock`. No worker process spawns until you click launch. | Default daily workflow with explicit control over every wave. |
| **`armed`** | Automatically launches low-risk compatible parts within `max_parallel` and `wave_budget`. Honestly pauses and surfaces the exact blocker if `wave_budget` is exhausted or `FailFastBreaker` trips (never showing a misleading green "Auto" status). | Batch execution of prepared, independent work items. |
| **`paused`** | Suspends all new dispatches. If paused by `FailFastBreaker` (`paused_by_breaker`), the drawer shows the exact reason and a reset control. Proposal cards remain visible for manual triage. | Manual pause, **Stop All** emergency halt, or incident investigation. |

### Control Level (`control_level`: `A0 | A1 | A2 | A4`)

| Level | `A0` Checks | `A1` Clarifications & Intake | `A2` Plans & Green Submits | `A3` Critical / High-Risk / Taint / Quarantine | `A4` Local Merge |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`A0`** *(default)* | Automatic | Operator-only | Operator-only | **Operator-only (locked)** | Operator-only |
| **`A1`** | Automatic | Delegated to Chief (server-verified + Override) | Operator-only | **Operator-only (locked)** | Operator-only |
| **`A2`** | Automatic | Delegated to Chief | Delegated when `A0` is 100% green (`diff_loc <= 350`) | **Operator-only (locked)** | Operator-only |
| **`A4`** | Automatic | Delegated to Chief | Delegated when `A0` is 100% green | **Operator-only (locked)** | Delegated with veto window + 1-click Undo |

> [!IMPORTANT]
> **`A3` is intentionally omitted from the `control_level` selector:** high-risk diffs, protected security perimeter files, active IFC taint, quarantined untrusted intake, and critical stop-work escalations are never delegated even at `control_level = A4`. Keep **`A0-A4`** approval gates strictly separate from **`--tier l0|l1|l2`** context disclosure tiers.

---

## CLI Runner Presets and Process Isolation

Built-in presets (`internal/coordinator/presets.go`) support three CLI agents out of the box:

| Profile | Binary | Output Stream | Prompt Passing |
| :--- | :--- | :--- | :--- |
| **`codex`** | `codex` | `codex-jsonl` (`exec --full-auto --json -`) | `stdin` |
| **`claude`** | `claude` | `claude-jsonl` (`--output-format stream-json`) | `stdin` |
| **`agy`** | `agy` | `claude-jsonl` (`--output-format stream-json`) | `-p={{prompt}}` argument |

### Worker Security Boundaries

- **Strictly operator-only:** All `/api/coordinator/*` and `/api/runners/*` endpoints return **`403 Forbidden`** for `agent` and `connector` principals -- an AI agent can never raise concurrency, change `control_level`, enable `armed` mode, or spawn sibling workers.
- **Scrubbed environment (`BuildAgentEnv`):** Child workers receive only an explicit allowlist of variables (`PATH`, `HOME`, `TERM`, `LANG`, `LC_ALL`, `USER`, `SHELL`, `TMPDIR`) plus run markers (`VRN_AGENT_MODE=1`, `VRN_TASK`, `VRN_PART`, `VRN_RUN`, `VRN_HOLDER`, `VRN_PORT`). `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN`, `VRN_ALLOW_DIRECT_MAIN`, and `VRN_HOOK_UNBOUND_MAIN` are physically stripped.
- **Worktree and `-pgid` isolation:** Every dispatch runs in its own `.worktrees/` checkout, registered `work_run`, and process group (`Setpgid = true`). A watchdog flags `stalled` workers, and `FailFastBreaker` halts cascading failures before they burn tokens.

---

## Related Reading

- [Concepts: Three-Loop Coordinator Agent (Chief of Staff)](../concepts/coordinator-agent.md)
- [Working in Sliding Desk](sliding-desk.md)
- [External Signals and Quarantine](external-signals.md)
- [Research: Coordinator Security and Proactive Agents](../../research/coordinator-security-and-proactive-agents.md)
- [ADR-0021: Chief Coordinator, Quarantined Intake, and Action Cards](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [ADR-0025: Vernier Craft Philosophy -- Chat-First and Honest Form](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)
- [ADR-0029: Approval Gates (A0-A4) and Unified Control Level](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
- [HTTP API `/api/coordinator/*` and Security Policy](../../dev/api-and-mcp.md)
