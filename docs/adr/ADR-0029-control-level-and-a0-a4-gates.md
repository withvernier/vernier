---
status: superseded
affects_c4: [agent, desk, desk-orchestration, desk-transaction, coord, coordinator, model, gitcheck, spec-catalog, ui-kit, ui-api, ui-desk, ui-hq, macos-shell, skill-catalog]
capabilities: [mail, work-review, worktree-git, agent-inbox, context-sources, spec-governance]
---

# ADR-0029: Approval Gates (A0-A4), Unified Control Level, and Coordinator-Delegated Decisions

> **Superseded by [ADR-0046](ADR-0046-orthogonal-autonomy-axes.md).** Одномерная кумулятивная шкала `A0–A4` заменена на ортогональные оси автономности (`auto_stage`, `max_auto_risk`, параметры смены) с сохранением фундамента `A0`, разделения шкалы контекста `L0–L2` и совместимого маппинга `control_level` на переходный период.

## Summary in Four Rules

1. **Strict two-scale separation.** `L0 / L1 / L2` denote Context Disclosure Tiers (`--tier l0|l1|l2`) exclusively and remain unchanged. `A0 / A1 / A2 / A3 / A4` denote Approval Gates exclusively across Go, CLI, OpenAPI, PostgreSQL, Web UI, macOS, i18n catalogs, and documentation.
2. **Unified Cumulative Control Level (`a0 | a1 | a2 | a3 | a4`) with mandatory A0 machine checks.** Operators select one cumulative `control_level` from `a0 | a1 | a2 | a3 | a4` (Operator-only; `403 Forbidden` for agents). At `a0`–`a2`, `A3` (critical blockers, high-risk diffs, protected security perimeter, `diff_loc > 350`, IFC taint, quarantined untrusted intake) remains strictly Operator-only. Explicitly selecting `a3` or `a4` delegates `A3` gates as well, while deterministic `A0` machine checks (`Evaluator`, `test-guard`, `reflexion`, `erosion`), merge checks, clean target branch, and operator-only `control_level` mutation remain strictly fail-closed.
3. **Visible, server-verified decisions owned by Chief Coordinator.** Chief Coordinator reviews bounded `pending_decisions` in `CoordinatorTurnPacket` and emits structured `gate_decision` Action Cards with verifiable rationale. Desk always persists every card before running server-verified `EvaluateControlGate` (never trusting LLM self-reported risk), executing allowed actions as `actor = "coordinator:chief"` with linked `autonomy_audit_log` records, or holding blocked cards as `pending` with explicit blockers.
4. **Full reversibility and calibrated trust without silent escalation.** Operators see inline `gate_decision` cards, Coordinator attribution badges, and 1-click Override (`A1`/`A2`), Veto (`A4` pending), and Undo (`A4` merged) across Coordinator chat, Task Stream, and EntitySheet. `POST /api/coordinator/autonomy/override` reverses `A1`/`A2` decisions and notifies active/watching workers over SSE immediately. Trust-calibration metrics surface advisory hints only and never auto-escalate `control_level`.

## Context

Earlier Vernier specifications introduced two distinct `L*` scales that collided in CLI flags, API payloads, UI badges, and engineering prose:

- **Context Disclosure Tiers (`L0 / L1 / L2`):** progressive context loading in `vrn agent context --tier l0|l1|l2` and `internal/openspec/` ([ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0015](ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md)).
- **Approval and Risk Gates (`L0..L4`):** decision boundaries across deterministic checks, clarifications, plan/result review, critical escalations, and Git integration ([ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0024](ADR-0024-agent-dx-and-risk-proportional-autonomy.md)).

Reusing `L0..L2` for both context depth and approval gates created persistent ambiguity for human operators and coding agents alike (for example, confusing an `L1` context slice with an `L1` clarification blocker).

At the same time, the initial Autonomy Dial (`strict`, `semi_auto`, `green_autopilot` in [ADR-0024](ADR-0024-agent-dx-and-risk-proportional-autonomy.md) and `internal/desk/coord/autonomy.go`) exposed three operational limitations as fleet concurrency grew:

1. **No safe delegation path for routine clarifications (`A1`):** worker questions (`ask`) and low-risk internal proposals always blocked on human input, even when a worker supplied a clear recommended option and Chief Coordinator already held full project context.
2. **Opaque deterministic auto-accept (`system:green_autopilot`):** automatic approvals operated silently outside Chief Coordinator's visible decision stream and lacked a dedicated reversal path (`override`) for delegated `A1`/`A2` decisions with immediate worker notification.
3. **Opaque mode names (`strict` / `semi_auto` / `green_autopilot`):** prose labels obscured which concrete approval gates were delegated vs locked, whereas gate-aligned cumulative control levels (`a0`, `a1`, `a2`, `a3`, `a4`) make the active delegation boundary self-evident.

This decision builds directly on [ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0013](ADR-0013-external-ingress-provenance-and-claims.md), [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0024](ADR-0024-agent-dx-and-risk-proportional-autonomy.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), and [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md).

## Decision

### 1. Two-Scale Disambiguation (`L0-L2` vs `A0-A4`)

Vernier separates context disclosure depth from approval authority into two non-overlapping scales:

| Scale | Domain | Canonical Values | Meaning |
| :--- | :--- | :--- | :--- |
| **`L0 / L1 / L2`** | Context Disclosure Tiers | `l0`, `l1`, `l2` (`--tier l0\|l1\|l2`) | Progressive context budget and material granularity only. Unchanged. |
| **`A0 / A1 / A2 / A3 / A4`** | Approval Gates | `A0`, `A1`, `A2`, `A3`, `A4` | Verification and approval authority gates across review, mail, coordinator, and Git integration. |

Canonical definition of the five Approval Gates (`A0..A4`):

| Gate | Scope | Authority and Invariants |
| :--- | :--- | :--- |
| **`A0`** | Deterministic machine checks: unit/integration tests, `test-guard`, `spec validate`, `arch check -reflexion -strict`, `arch check -erosion`, isolated `evaluate` (`tree_sha` + `scenario_evidence`), and plan preflight. | Automated baseline. Must be 100% green before any delegated `A2` acceptance or `A4` merge can pass. |
| **`A1`** | Clarifications and low-risk internal intake: worker `ask` questions with structured `-option` choices (and optional `-recommend` / `-recommend-reason`), and low-risk local `proposal` triage. | Delegable to Chief Coordinator when `control_level >= a1` and Chief is enabled. When Chief is disabled, `ask` questions remain fail-closed to Operator-only, while trusted local low-risk `proposal` items (server-verified) auto-accept at `control_level >= a1` (and auto-approve an attached green plan draft at `control_level >= a2`). |
| **`A2`** | Plan approval (`plan`) and green part acceptance (`submit` review when `A0` is 100% green, `risk in {low, medium}`, `diff_loc <= 350`, no protected perimeter, no taint, not audit-sampled). | Delegable when `control_level >= a2`. |
| **`A3`** | Critical blockers (`critical`), high-risk changes (`risk == high`), protected security perimeter paths, `diff_loc > 350`, active IFC `tainted` lineage, and quarantined `untrusted` external intake. | Operator-only by default at `a0`–`a2`. Explicitly opt-in delegable when Operator sets `control_level >= a3` (`a3` or `a4`); deterministic `A0` machine checks remain strictly mandatory. |
| **`A4`** | Local Git integration and merge (`merge_result` / PR integration) after `A0` and `merge_checks` pass with clean target branch (`dirty_paths == []`). | Cumulatively delegates `A1` + `A2` + `A3` + `A4` when `control_level == a4`, always guarded by mandatory `A0` checks, `merge_checks`, clean target branch, a configurable veto window (`veto_pending`), and 1-click atomic Undo via `pre_merge_sha`. |

### 2. Unified Cumulative Control Level (`control_level`: `a0 | a1 | a2 | a3 | a4`)

Vernier replaces the legacy three-value `autonomy_mode` with a gate-aligned cumulative `control_level` enum stored in `coordinator_settings` (`internal/desk/sql/migrations/`):

| `control_level` | `A0` Machine Checks | `A1` Clarifications & Low-Risk Intake | `A2` Plan & Green Submit | `A3` Critical / High-Risk / Security / Taint / Quarantine | `A4` Local Git Merge |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **`a0`** (default) | Mandatory automatic | Operator-only | Operator-only | Operator-only | Operator-only |
| **`a1`** | Mandatory automatic | Delegated to Chief Coordinator (server-verified) | Operator-only | Operator-only | Operator-only |
| **`a2`** | Mandatory automatic | Delegated to Chief Coordinator | Delegated (low/medium risk, `<= 350 LOC`, outside protected perimeter, no taint/quarantine) | Operator-only | Operator-only |
| **`a3`** | Mandatory automatic | Delegated to Chief Coordinator | Delegated | **Delegated (lifts A3 blockers: critical, high risk, perimeter, `> 350 LOC`, IFC taint, untrusted intake)** | Operator-only |
| **`a4`** | Mandatory automatic | Delegated to Chief Coordinator | Delegated | **Delegated (cumulative with A3)** | Delegated with veto window + 1-click Undo (clean target branch + `merge_checks` mandatory) |

#### Operator-Selectable Cumulative `A0 -> A1 -> A2 -> A3 -> A4` Scale (Addendum)

Originally this ADR excluded `a3` from `control_level` so that `A3` could never be delegated. Operational dogfooding showed that operators working on trusted repositories with strong deterministic `A0` gates still need an explicit, auditable way to delegate `A3` decisions (for example, diffs exceeding 350 LOC, protected perimeter refactors, or critical reviews) without disabling Vernier's verification pipeline:

- The Control Level switcher presents all five cumulative positions: **`A0 | A1 | A2 | A3 | A4`**.
- **Default-safe boundary:** `a0` remains the default, and `a0`–`a2` keep every `A3` condition strictly Operator-only.
- **Explicit operator opt-in for `A3`:** selecting `a3` or `a4` requires an explicit Operator-only `PUT /api/coordinator/autonomy` (`403 Forbidden` for agents and connectors). Selecting `a3` cumulatively delegates `A1` + `A2` + `A3` while keeping `A4` local Git merges Operator-only; selecting `a4` cumulatively delegates `A1` + `A2` + `A3` + `A4`.
- **Non-negotiable `A0` fail-closed floor:** no `control_level` (including `a3` and `a4`) can bypass deterministic `A0` machine checks (`Evaluator`, `test-guard`, `spec validate`, `arch check -reflexion -strict`, `arch check -erosion`, plan preflight), `merge_checks`, clean target branch (`dirty_paths == []`), veto windows, 1-click Undo/Override, or audit logging.

#### Implementation Reconciliation Addendum (v0.5.x)

Subsequent implementation and migration work (`034_control_level_and_a_gates.sql`, `037_control_level_a3.sql`, and package extraction under [ADR-0031](ADR-0031-desk-package-boundaries.md)) refined four concrete contract details from the original design prose:

- **Trusted local `A1` proposals when Chief is disabled:** while `ask` clarifications remain strictly fail-closed to Chief Coordinator / Operator, server-verified trusted local low-risk `A1` proposals auto-accept when `control_level >= a1` even if `chief_enabled == false` (`internal/desk/transaction/work_receive.go:maybeAutoAcceptProposal`, `internal/desk/coord/autonomy.go`); at `control_level >= a2`, an attached green plan draft is also auto-approved.
- **Synchronized `autonomy_mode` mirror:** `ControlLevelToLegacyMode` (`internal/desk/coord/autonomy.go`) maps `a1 -> "a1"` and `a3 -> "a3"` (alongside `a0 -> "strict"`, `a2 -> "semi_auto"`, `a4 -> "green_autopilot"`), matching migrations `034_control_level_and_a_gates.sql` and `037_control_level_a3.sql`.
- **`GateDecisionPayload` and `veto_pending` placement:** `GateDecisionPayload` is defined in `internal/coordinator/chief_gate.go` with action field `action` (6 values: `answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `approve_critical`, `merge_result`); `veto_pending` status is stored on `autonomy_audit_log.status`, while `coordinator_action_card.status` uses `auto_executed` and `overridden`.
- **Calibration telemetry shape:** `AutonomyCalibrationStats` (`internal/desk/coord/autonomy.go`) exposes `delegated_count`, `override_count`, `override_rate`, `a1_followed_count`, `a1_total_count`, `suggested_level`, and `suggestion_reason` (without a separate `agreement_rate` field).

#### Legacy Compatibility Mapping and Input Normalization

To support rolling transitions across API clients, scripts, and historical records during the hard-cut migration, Desk normalizes legacy inputs at API/CLI/storage boundaries while emitting canonical `A0..A4` and `a0 | a1 | a2 | a3 | a4` values:

| Legacy Input | Canonical Value | Compatibility Notes |
| :--- | :--- | :--- |
| `autonomy_mode = "strict"` | `control_level = "a0"` | Exact bidirectional mapping (`strict <-> a0`). |
| `autonomy_mode = "a1"` | `control_level = "a1"` | Synchronized via `ControlLevelToLegacyMode` (`a1 -> "a1"`, migration `034_control_level_and_a_gates.sql`). |
| `autonomy_mode = "semi_auto"` | `control_level = "a2"` | Exact bidirectional mapping (`semi_auto <-> a2`). |
| `autonomy_mode = "a3"` | `control_level = "a3"` | Synchronized via `ControlLevelToLegacyMode` (`a3 -> "a3"`, migration `037_control_level_a3.sql`; `A4` merge stays Operator-only). |
| `autonomy_mode = "green_autopilot"` | `control_level = "a4"` | Exact bidirectional mapping (`green_autopilot <-> a4`, now cumulative across `A1`–`A4`). |
| Stage / gate input `"L0"`..`"L4"` | `"A0"`..`"A4"` | Normalized on input in `EvaluateControlGate` and CLI/API parsers; canonical responses and DB rows store `"A0"`..`"A4"`. |
| `--tier l0\|l1\|l2` | `l0`, `l1`, `l2` | Never normalized to `A*`; strictly preserved for Context Disclosure Tiers. |

### 3. Coordinator-Delegated Decision Model ("Visible Decisions Owned by Chief Coordinator")

Rather than silently auto-accepting tasks behind the operator's back, Vernier routes delegated decisions through Chief Coordinator ([ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md)) so every delegated action carries verifiable rationale and an auditable Action Card:

1. **Structured Worker Recommendations (`vrn agent ask`):**
   - `vrn agent ask` (`internal/agentcli/cmd_write.go`) gains two optional flags: `-recommend <option>` (server-validated to match one of the declared `-option` choices) and `-recommend-reason <text>` (concise technical basis for the recommendation).
   - Worker recommendations are advisory signals, never binding decisions.
2. **Bounded `pending_decisions` in `CoordinatorTurnPacket`:**
   - `CoordinatorTurnPacket` (`internal/coordinator/chief.go`, strictly bounded `<= 16 KiB`) adds:
     - `pending_decisions`: compact descriptors of open `A1`, `A2`, `A3`, and `A4` decision items (identifiers, task/part keys, gate code, structured options, worker recommendation if present, `A0` verification summary, risk tier, diff LOC).
     - `safety.control_level`: current canonical control level (`a0 | a1 | a2 | a3 | a4`).
   - **IFC Exclusion Invariant:** `pending_decisions` structurally excludes `confidentiality == "private"` records and raw `integrity == "untrusted"` bodies per [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md) and [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md). Untrusted external ingress enters Chief context only through schema-validated `IntakeBrief` summaries and stays Operator-only at `a0`–`a2` (delegable only when the operator explicitly selects `a3` or `a4`).
3. **Structured `gate_decision` Action Cards:**
   - Chief Coordinator's closed Action Card schema (`internal/coordinator/chief_schema.go`, `internal/coordinator/chief_gate.go`) adds kind `gate_decision` with `GateDecisionPayload`.
   - Each `gate_decision` card specifies a closed `proposed_action.action` enum (6 values):
     - `answer_question` (`A1`)
     - `accept_proposal` (`A1`)
     - `approve_plan` (`A2`)
     - `approve_submit` (`A2`)
     - `approve_critical` (`A3`)
     - `merge_result` (`A4`)
   - Every card includes verifiable `rationale` references (task/request/letter/commit/evidence IDs), zero raw LLM confidence percentages ([ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md)), and an explicit stance on any worker recommendation: Chief may **agree** (`followed_recommendation = true`), **override** (`followed_recommendation = false`), or **escalate** to the Operator.
4. **Always-Persist, Server-Verified Execution (`EvaluateControlGate`):**
   - Desk **always** persists every valid `gate_decision` Action Card into `coordinator_action_card` before checking delegation eligibility, guaranteeing 100% visibility regardless of outcome.
   - Desk then evaluates `EvaluateControlGate` (`internal/desk/coord/autonomy.go`) exclusively from authoritative server state (PostgreSQL rows, `AssessRisk` / `result_risk`, `internal/desk/riskpath`, active taint table, Evaluator `ScenarioEvidence` + `tree_sha`, `test-guard`, `reflexion`, `erosion`, `merge_checks`, `dirty_paths`, and `diff_loc`). LLM self-reported `risk_level` or prose claims are **never** trusted to bypass a gate.
   - **Allowed path:**
     - Desk executes the domain command under `actor = "coordinator:chief"` (validated by the PostgreSQL `validate_answer()` trigger updated in migrations `034_control_level_and_a_gates.sql` and `037_control_level_a3.sql`).
     - For `A1`, `A2`, and (when `control_level >= a3`) `A3`, the card transitions to status `auto_executed`. For `A4`, the merge enters the veto window with `autonomy_audit_log.status = 'veto_pending'` and executes only if unvetoed when the window expires.
     - Desk records an `autonomy_audit_log` entry linked to `card_id` and `followed_recommendation`, storing the full `gate_snapshot` JSON and publishing an immediate SSE update.
   - **Blocked path (fail-closed):**
     - Execution is blocked whenever **any** of the following holds: `control_level` is lower than the item's required gate; any required `A0` check or plan preflight is missing or failed; deterministic `audit_sample_pct` sampling selects the item (`audit_sampled = true`); or, when `control_level < a3` (`a0`–`a2`), any `A3` blocker applies (gate is `A3`, server-computed `risk == high`, any changed/planned path touches the protected security perimeter, active IFC taint exists on the task/run, `diff_loc > 350`, an open `A3`/critical blocker exists, or the source is quarantined `untrusted` ingress). At `control_level >= a3` (`a3` or `a4`), those `A3` blockers are explicitly lifted while deterministic `A0` machine checks remain strictly mandatory.
     - The persisted `gate_decision` card stays in `pending` status for the human Operator with explicit, structured `blockers` attached and an `autonomy_audit_log` escalation record (`escalated` or `audit_sample`).
5. **Fail-Closed Fallback When Chief Coordinator Is Disabled:**
   - When `chief_enabled == false`, **`ask` clarifications (`answer_question`) always stay Operator-only** (never blind-answered by heuristics). By contrast, server-verified trusted local low-risk `A1` proposals auto-accept at `control_level >= a1` (`internal/desk/transaction/work_receive.go:maybeAutoAcceptProposal`, `internal/desk/coord/autonomy.go`), and when `control_level >= a2`, an attached green plan draft is also auto-approved under full server checks.
   - Green **`A2`**, **`A3`** (when `control_level >= a3`), and **`A4`** (`merge_result` with 100% green `A0` and `merge_checks`) may still follow deterministic policy under `actor = "system:green_autopilot"` when `control_level` permits (`a2` / `a3` / `a4`), enforcing the exact same `EvaluateControlGate` invariants (mandatory `A0` checks, `audit_sample_pct`, `A3` blockers below `a3`, veto window, and Undo) and writing full visible `autonomy_audit_log` records.

### 4. Full Visibility, Reversibility, and Trust Calibration

1. **Operator-Only Top-Bar Control Level Switcher:**
   - The Sliding Desk top bar (`ui-desk`, `ui-kit`, `macos-shell`) exposes a compact 5-level Control Level selector (`A0 | A1 | A2 | A3 | A4`) backed by `GET /api/coordinator/autonomy` and `PUT /api/coordinator/autonomy` (`internal/desk/orchestration/coordination/api_coordinator.go`).
   - Mutating `control_level`, `audit_sample_pct`, or `merge_veto_seconds` is strictly Operator-only; agent and connector tokens receive `403 Forbidden`.
   - Hover/popover details explicitly explain that `A3`/`A4` delegate critical/high-risk/perimeter/taint/quarantine gates while deterministic `A0` machine checks (`Evaluator`, `test-guard`, `reflexion`, `erosion`) always remain mandatory.
2. **Inline Chat Cards and Stream/EntitySheet Attribution:**
   - Chief Coordinator chat (`ui-hq`) renders `gate_decision` cards inline with decision kind, verifiable rationale, worker recommendation comparison (`followed_recommendation`), live status (`auto_executed`, `veto_pending`, `pending`, `overridden`), and explicit blockers when held.
   - Task Stream items and EntitySheet cards (`ui-desk`) display a clear Coordinator attribution badge (`coordinator:chief` or `system:green_autopilot`) alongside 1-click **Override** (for `A1`/`A2`), **Veto** (for `A4` in `veto_pending`), and **Undo** (for recently merged `A4` commits).
3. **Operator-Only `POST /api/coordinator/autonomy/override` and Immediate Worker SSE:**
   - Desk adds `POST /api/coordinator/autonomy/override` (Operator-only; `403 Forbidden` for agents/connectors) to reverse delegated `A1` or `A2` Coordinator decisions (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`).
   - An override records the operator's replacement answer/verdict and reason, marks the audit entry and linked `gate_decision` card `overridden`, re-opens or updates the target task/request state transactionally, and publishes an immediate Desk SSE event so active or `watch`/`wait`-subscribed workers receive the updated decision without polling or acting on stale state.
4. **Trust-Calibration Metrics Without Silent Escalation:**
   - `GET /api/coordinator/autonomy` exposes server-computed `AutonomyCalibrationStats` (`internal/desk/coord/autonomy.go`) derived deterministically from `autonomy_audit_log`:
     - `delegated_count` / `override_count`: total delegated decisions and operator reversals in the calibration window.
     - `override_rate`: fraction of delegated decisions reversed by Operator (`override`, `veto`, or `undo`).
     - `a1_followed_count` / `a1_total_count`: how often delegated `A1` decisions followed the worker's `-recommend` option.
     - `suggested_level` / `suggestion_reason`: non-binding advisory level hint (for example, suggesting step-down when `override_rate` rises or step-up only after sustained low override volume).
   - **Hard Invariant:** `suggested_level` is advisory UI information only. Desk **never** auto-escalates `control_level` without an explicit Operator `PUT /api/coordinator/autonomy` action.

### 5. Hard-Cut Migration Plan (`L0..L4 -> A0..A4`)

To eliminate scale confusion cleanly without leaving dual terminology in user-facing surfaces, Vernier performs a coordinated hard-cut from `L0..L4` approval gates to `A0..A4`:

- **Database (migrations `034_control_level_and_a_gates.sql` and `037_control_level_a3.sql` in `internal/desk/sql/migrations/extra/`):**
  - Store `control_level` (`a0 | a1 | a2 | a3 | a4`, default `a0`, backfilled from `autonomy_mode`) in `coordinator_settings`.
  - Extend `coordinator_action_card` to accept kind `gate_decision` / `escalation_a3` and statuses `auto_executed`, `overridden` (while `veto_pending` lives on `autonomy_audit_log.status`).
  - Extend `autonomy_audit_log` with `card_id`, `followed_recommendation`, `override_reason`, `overridden_at`, `veto_pending` status, and `A1`/`A2`/`A3`/`A4` stage constraints.
  - Extend `validate_answer()` trigger to permit `actor_id = 'coordinator:chief'` alongside `'local'` and `'system:green_autopilot'` when server gate checks authorize execution.
  - Persist optional `recommended_option` and `recommended_reason` on `ask` questions.
- **Backend & CLI (`internal/desk/`, `internal/coordinator/`, `internal/agentcli/`, `internal/gitcheck/`, `internal/openspec/`, `cmd/vrn-agent/`):**
  - Implement `EvaluateControlGate`, `gate_decision` persistence and dispatch, `pending_decisions` packet builder with IFC filter, `vrn agent ask -recommend` / `-recommend-reason`, `POST /api/coordinator/autonomy/override`, calibration metrics, and `L0..L4 -> A0..A4` hard-cut with legacy input normalization.
  - Keep `--tier l0|l1|l2` untouched across `context`, `materials`, and OpenSpec disclosure code.
- **OpenAPI, Web UI, macOS, 9 i18n Catalogs, and Docs (`web/src/`, `macos/`, `internal/i18n/`, `docs/`, `skills/`):**
  - Regenerate OpenAPI types, ship the top-bar `A0 | A1 | A2 | A3 | A4` Control Level switcher, inline `gate_decision` cards, attribution badges, 1-click Override/Veto/Undo controls, calibration widget, and hard-cut all approval-gate labels from `L0..L4` to `A0..A4` across all 9 locales (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) per [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md).

## Considered Alternatives

| Area | Rejected Alternative | Reason for Rejection | Selected Approach |
| :--- | :--- | :--- | :--- |
| **Gate naming** | Keep `L0..L4` for approval gates alongside `L0..L2` context tiers | Perpetuates daily confusion between `--tier l1` context disclosure and `L1` clarification gates across CLI, UI, and docs. | Hard-cut approval gates to `A0..A4`; reserve `L0..L2` strictly for `--tier l0\|l1\|l2` context disclosure. |
| **Control Level enum** | Permanently forbid `a3` delegation in every workspace or allow bypassing `A0` checks | Forcing human clicks on every `>350 LOC` or perimeter refactor blocks trusted high-autonomy workflows, while disabling `A0` machine checks destroys deterministic verification. | Cumulative Operator-only `a0 \| a1 \| a2 \| a3 \| a4`: `A3` is Operator-only by default at `a0`–`a2`, explicitly delegable at `a3`/`a4`, and `A0` checks remain strictly mandatory. |
| **A1 delegation when Chief is disabled** | Auto-pick the worker's `-recommend` option deterministically when Chief is off | Blind rubber-stamping without independent semantic review undermines clarification quality and masks requirement drift. | Fail closed for `ask` clarifications (always Operator-only when Chief is off); only server-verified trusted local low-risk proposals (`control_level >= a1`, plus green plan drafts at `>= a2`) and green `A2`/`A3`/`A4` may use deterministic fallback. |
| **Risk verification for Chief cards** | Trust `risk_level` emitted by Chief Coordinator in `gate_decision` | LLM output is non-authoritative and susceptible to miscalibration or indirect prompt pressure. | Always run server-verified `EvaluateControlGate` over DB/Git/Evaluator truth; ignore LLM self-reported risk for authorization. |
| **Trust calibration** | Automatically raise `control_level` after N un-overridden decisions | Silent escalation removes informed human consent and reintroduces automation complacency. | Compute `override_rate`, `delegated_count`, `a1_followed_count`, `a1_total_count`, and advisory `suggested_level` only; require explicit Operator action to change level. |

## Consequences

- **Positive:**
  - Eliminates `L*` scale collision between context tiers (`L0-L2`) and approval gates (`A0-A4`) across the entire system.
  - Unblocks routine `A1` clarifications and low-risk intake via Chief Coordinator with full auditability, rationale, and 1-click Operator override.
  - Gives operators a transparent, cumulative `A0 -> A1 -> A2 -> A3 -> A4` dial where `A3` defaults to human-only at `A0`–`A2` and can be explicitly delegated at `A3`/`A4` without weakening deterministic `A0` machine verification.
  - Preserves deterministic server-side verification, IFC isolation, probabilistic audit sampling, veto windows, and atomic Undo.
- **Trade-offs and risks:**
  - Hard-cutting `L0..L4` to `A0..A4` touches Go, OpenAPI, Web UI, macOS, 9 i18n catalogs, and docs (mitigated by temporary input normalization at API/CLI edges and staged execution across R1/R2/UI waves).
  - Delegating `A3` at `control_level >= a3` widens Coordinator authority over high-risk diffs, protected perimeter edits, and tainted/quarantined items (mitigated by Operator-only `control_level` mutation with `403` for agents, mandatory `A0` machine checks, visible `gate_decision` cards, and 1-click Override/Veto/Undo).
  - Delegating `A1`/`A2`/`A3` to Chief Coordinator increases token usage slightly per pending decision batch (mitigated by `CoordinatorTurnPacket <= 16 KiB`, Event Coalescer batching, and `pending_decisions` bounding).
  - Workers acting on a delegated decision that is later overridden must converge quickly (mitigated by immediate Desk SSE notification on `POST /api/coordinator/autonomy/override`).

## Verification

1. **R1 (this ADR and archived OpenSpec change `openspec/changes/archive/control-level-and-a-gates/`):**
   - `vrn agent spec validate` and `vrn agent spec validate control-level-and-a-gates` pass with `valid: true` and zero errors or new warnings.
   - `vrn agent adr show ADR-0029` resolves C4 components and OpenSpec capabilities against `openspec/architecture.yaml`.
   - `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion -base main`, and `vrn agent test-guard -base main -head HEAD` pass cleanly.
   - `ADR-0029` is registered in `docs/adr/README.md`.
2. **R2 and subsequent implementation waves:**
   - Unit and PostgreSQL integration tests in `internal/desk/`, `internal/coordinator/`, and `internal/agentcli/` verify: `EvaluateControlGate` cumulative invariants (`A3` blocked at `a0`–`a2`, `A3` lifted at `a3`/`a4` while `A0` checks remain mandatory, `A4` blocked at `a3`), legacy normalization (`strict/semi_auto/green_autopilot` and `L0..L4`), `gate_decision` always-persist and `coordinator:chief` execution, fail-closed `A1` when Chief is disabled, `POST /api/coordinator/autonomy/override` + SSE worker notification, `403 Forbidden` for agent tokens, calibration metrics without auto-escalation, and `vrn agent ask -recommend` validation.
   - UI, macOS, and i18n CI gates verify the top-bar `A0 | A1 | A2 | A3 | A4` switcher, inline `gate_decision` cards, Override/Veto/Undo controls, and 9-locale key/placeholder parity.
