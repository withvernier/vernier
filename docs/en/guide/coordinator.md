# Built-in Coordinator and HQ

**HQ** (the built-in Coordinator inside `vrn-desk`) is Vernier's orchestration plane for parallel AI coding agents. Instead of manually juggling terminal tabs, tracking overlapping `git worktree` paths, and watching for stalled processes, you manage non-conflicting execution waves, CLI runner profiles, and wave budgets from one cockpit — while keeping every **A0–A4** approval gate, `PreToolUse` hook, and `test-guard` invariant intact.

For the full architectural specification of the three-loop **Chief of Staff Coordinator**, Quarantined Intake Spoke, unified Control Level (`A0 | A1 | A2 | A4`, with `A3` permanently operator-only), and `gate_decision` Action Cards, see [ADR-0021](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md), and [Concepts Overview](../concepts/overview.md).

## Deterministic MWIS wave scheduler

At the core of the Coordinator sits a deterministic **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) scheduler that recomputes eligible work after every meaningful revision change:

1. **Compatible parts (`schedule.compatible`):** Parts with an approved **A2** plan whose `allowed_paths` are pairwise **disjoint** from each other and from every currently active run.
2. **Waiting parts (`schedule.waiting`):** Parts that cannot start yet, paired with an exact diagnostic reason — overlapping write paths with an active run, an incomplete `R1 -> R2` dependency, an open **A3** critical escalation, or an unapproved plan.
3. **Database-enforced uniqueness:** A partial unique index (`coordinator_dispatch_active_uniq`) in PostgreSQL 17 guarantees that a `(task_key, part_key)` pair can never have two concurrent active dispatches.

```mermaid
flowchart TB
    STATE["PostgreSQL 17 + Git Snapshot"] --> MWIS["MWIS Scheduler (internal/schedule)"]
    MWIS -->|"compatible (disjoint paths)"| QUEUE["Suggested Dispatch Queue"]
    MWIS -->|"waiting (exact block reason)"| WAIT["Waiting List in HQ"]
    QUEUE -->|"suggest: operator click · armed: auto within wave_budget"| SUP["DeskCoordinatorSupervisor (worktree + -pgid + scrubbed env)"]
    SUP --> WORKERS["CLI Workers (codex / claude / agy)"]
    WORKERS -->|"watchdog + FailFastBreaker"| AUDIT["Live Logs, Progress, and A2 Acceptance"]
```

## Three Coordinator modes

Switch modes directly from the top bar `CoordinatorHeaderPill` or inside **HQ**:

| Mode | Behavior | When to use |
| :--- | :--- | :--- |
| **`suggest`** *(default)* | Computes the optimal MWIS wave and presents a suggestion bar (`CoordinatorSuggestBar`). No worker process spawns until you explicitly click **Launch** (with your chosen CLI profile). | Default daily workflow with full manual control over every wave. |
| **`armed`** | Automatically launches low-risk compatible parts within `max_parallel` and `wave_budget`. Automatically pauses if the wave budget is exhausted or `FailFastBreaker` trips. Gate delegation follows the operator-only `control_level` (`A0/A1/A2/A4`); **A3** escalations and `risk_level = high` Action Cards are **never** delegated. | Batch execution of prepared, independent work items. |
| **`paused`** | Suspends all new dispatches. If paused by the circuit breaker (`paused_by_breaker`), HQ surfaces the exact trip reason and a reset control. | Manual pause, **Stop All** emergency halt, or incident investigation. |

## Managing waves and dispatches in HQ

Click the Coordinator pill in the top bar (which shows active dispatches, pending suggestions, or `!N` stalled workers) to open **HQ**:

1. **KPI strip and limits:** Live counters for *Active*, *Suggested*, *Waiting*, and *Wave Budget*, plus editable bounds for `max_parallel` (`1..32`), `wave_budget` (`1..100`), and `default_profile`.
2. **Dispatch queue (`CoordinatorDispatchList`):**
   - **Approve** a single suggestion or a full wave while choosing the CLI profile per part.
   - **Skip** an outdated suggestion for the current plan revision.
   - **Stop** an individual worker (terminates its entire `-pgid` process group) or **Retry** a stalled/failed dispatch.
   - **Stop All (`POST /api/coordinator/stop-all`):** Immediately transitions the Coordinator to `paused` and terminates every active worker process group.
3. **Streaming log viewer (`CoordinatorLogViewer`):** Inspect the live tail of any dispatch (`GET /api/coordinator/dispatches/{id}/logs?tail=...`) without leaving the desk, with one-click navigation to the task sheet.
4. **CLI runner profiles (`CoordinatorRunnersPanel`):** Auto-discovers installed CLIs, checks hook readiness, runs **Dry-Run** (`POST /api/coordinator/runners/{id}/dry-run`) to verify binary and version, and atomically writes `runners.yaml` (`0600`).

## CLI runner presets and process isolation

Built-in presets support three CLI agents out of the box:

| Profile | Binary | Output Stream | Prompt Passing |
| :--- | :--- | :--- | :--- |
| **`codex`** | `codex` | `codex-jsonl` (`exec --full-auto --json -`) | `stdin` |
| **`claude`** | `claude` | `claude-jsonl` (`--output-format stream-json`) | `stdin` |
| **`agy`** | `agy` | `claude-jsonl` (`--output-format stream-json`) | `-p={{prompt}}` argument |

### Worker security boundaries

- **Strictly operator-only:** All `/api/coordinator/*` and `/api/runners/*` endpoints return **`403 Forbidden`** for `agent` and `connector` principals — an AI agent can never raise concurrency, arm auto-dispatch, or spawn sibling workers.
- **Scrubbed environment (`BuildAgentEnv`):** Child workers receive only an explicit allowlist of variables (`PATH`, `HOME`, `TERM`, `LANG`, `LC_ALL`, `USER`, `SHELL`, `TMPDIR`) plus run markers (`VRN_AGENT_MODE=1`, `VRN_TASK`, `VRN_PART`, `VRN_RUN`, `VRN_HOLDER`, `VRN_PORT`). `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN`, `VRN_ALLOW_DIRECT_MAIN`, and `VRN_HOOK_UNBOUND_MAIN` are physically stripped.
- **Worktree and `-pgid` isolation:** Every dispatch runs in its own `.worktrees/` directory, registered `work_run`, and process group (`Setpgid = true`). A watchdog flags `stalled` workers, and `FailFastBreaker` halts cascading failures before they burn tokens.

## Three-loop Chief of Staff Coordinator (`ADR-0021`)

Layered above deterministic MWIS scheduling and `DeskCoordinatorSupervisor` (Loop 3), Vernier's **Chief of Staff Coordinator** separates untrusted input from privileged orchestration across three strict loops:

1. **Loop 1 — Quarantined Intake Spoke (`0 tools`):** Processes raw untrusted `.eml`, Jira, MCP, and external notes with **zero tool access**, producing structured, sanitized `IntakeBrief` summaries so raw external text never reaches the coordinator's decision context.
2. **Loop 2 — Event Coalescer + Chief Coordinator:** Coalesces bursts of SSE events across priority tiers `P0..P3` within a calibrated `10–18%` human intervention budget, wakes on demand (`Per-Turn CLI Resume`), and drafts editable **Action Cards** (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `gate_decision`, `escalation_a3`) with an explicit contrastive alternative (*foil*) for high-risk actions.
3. **Loop 3 — Deterministic Execution Plane & Control Level (`ADR-0029`):** Operators select `control_level` (`A0 | A1 | A2 | A4`; **`A3` is permanently locked to the human Operator**). Every `gate_decision` card is persisted and server-verified via `EvaluateControlGate` before delegated execution, with 1-click Override (`A1`/`A2`), Veto (`A4` pending), and Undo (`A4` merged), plus `expected_state_digest` checks (`409 Conflict` on stale state).

## Related reading

- [Sliding Desk and Four Spaces](sliding-desk.md)
- [External Signals and Quarantine](external-signals.md)
- [Core Concepts Overview](../concepts/overview.md)
- [ADR-0021: Chief Coordinator, Quarantined Intake, and Action Cards](../../adr/ADR-0021-chief-coordinator-and-quarantined-intake.md)
- [HTTP API `/api/coordinator/*` and Security Policy](../../dev/api-and-mcp.md)
