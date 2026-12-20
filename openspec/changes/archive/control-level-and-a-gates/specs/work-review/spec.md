# work-review Delta Specification (control-level-and-a-gates)

## ADDED Requirements

### Requirement: Two-Scale Disambiguation Between Context Tiers (L0-L2) and Approval Gates (A0-A4)

Components `desk`, `agent`, `coordinator`, and `model` SHALL classify approval authority exclusively with gates `A0`, `A1`, `A2`, `A3`, and `A4`, normalizing legacy `L0..L4` gate inputs to `A0..A4` at API and CLI boundaries while reserving `L0..L2` exclusively for `--tier l0|l1|l2` context disclosure.

#### Scenario: Legacy stage inputs normalize to A0-A4 while canonical responses emit A0-A4
- **WHEN** a legacy caller submits stage `L2` or `L4` to gate evaluation or `autonomy_mode` values `strict`, `semi_auto`, or `green_autopilot` to `PUT /api/coordinator/autonomy`
- **THEN** the server normalizes stages `L0..L4` to `A0..A4` and modes `strict`, `semi_auto`, `green_autopilot` to `control_level` values `a0`, `a2`, `a4` respectively, and stores and returns canonical `A*` and `a*` values

#### Scenario: Context disclosure tier flags remain unchanged
- **WHEN** an agent invokes `vrn agent context VRN-561 --tier l0`, `--tier l1`, or `--tier l2`
- **THEN** the CLI and server process `l0`, `l1`, and `l2` strictly as context disclosure tiers without rewriting them into `A0..A2` approval gate identifiers

### Requirement: Unified Control Level (a0, a1, a2, a4) and Non-Delegable A3 Invariant

Component `desk` SHALL enforce the operator-only `control_level` enum `{a0, a1, a2, a4}` (rejecting `a3` with `400 Bad Request` and rejecting all agent or connector mutations with `403 Forbidden`), and MUST keep gate `A3` (critical blockers, `risk == high`, protected security perimeter paths, active IFC taint, quarantined untrusted intake, and destructive actions) permanently Operator-only across every `control_level`.

#### Scenario: Agent attempt to change control_level or select a3 is rejected
- **WHEN** an actor with an agent token calls `PUT /api/coordinator/autonomy` with `control_level = "a2"`, or an operator calls `PUT /api/coordinator/autonomy` with `control_level = "a3"`
- **THEN** the agent request fails with `403 Forbidden` and the invalid `a3` request fails with `400 Bad Request` without modifying `coordinator_settings`

#### Scenario: A3 conditions fail closed to Operator even when control_level is a4
- **WHEN** `control_level` is `a4` and a candidate decision involves `risk == high`, a protected security perimeter path, active IFC taint, a `critical` blocker, or quarantined `untrusted` intake
- **THEN** `EvaluateControlGate` returns `allowed = false` with explicit `A3` blockers and holds the decision for Operator review

### Requirement: Always-Persist Server-Verified gate_decision Execution by Chief Coordinator

Component `desk` SHALL persist every schema-valid `gate_decision` Action Card (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `merge_result`) into `coordinator_action_card` before running server-verified `EvaluateControlGate`, and MUST verify all gate conditions from authoritative database, Git, and Evaluator state rather than LLM self-reported `risk_level`.

#### Scenario: Allowed A1 or A2 gate_decision executes as coordinator:chief with linked audit log
- **WHEN** `control_level` is `a1` or higher and Chief Coordinator emits a valid `gate_decision` card (`answer_question` or `approve_submit`) whose server-verified `EvaluateControlGate` check returns `allowed = true`
- **THEN** Desk persists the card, executes the decision with `actor = "coordinator:chief"`, transitions the card to `auto_executed`, and writes an `autonomy_audit_log` entry linked to `card_id` and `followed_recommendation`

#### Scenario: Blocked gate_decision stays pending with explicit blockers despite low LLM risk_level
- **WHEN** Chief Coordinator emits a `gate_decision` card claiming `risk_level = "low"`, while authoritative server state reports `diff_loc > 350`, a protected perimeter path, active taint, failed `A0` checks, or deterministic `audit_sample_pct` selection
- **THEN** Desk persists the card in status `pending` with explicit server-computed `blockers`, does not execute the action, and writes an `escalated` or `audit_sample` record to `autonomy_audit_log`

### Requirement: Fail-Closed Fallback When Chief Coordinator Is Disabled

WHEN `chief_enabled == false`, component `desk` SHALL keep all `A1` clarifications and proposals (`answer_question`, `accept_proposal`) strictly Operator-only, while permitting 100% green `A2` and `A4` items to follow deterministic `EvaluateControlGate` policy under `actor = "system:green_autopilot"` with full `autonomy_audit_log` visibility.

#### Scenario: A1 ask stays Operator-only when Chief Coordinator is disabled
- **WHEN** `control_level` is `a2` or `a4`, `chief_enabled` is `false`, and a worker submits `vrn agent ask` with `-recommend`
- **THEN** Desk does not auto-answer the question and leaves it pending for the human Operator

#### Scenario: Green A2 submit executes deterministic fallback when Chief is disabled
- **WHEN** `control_level` is `a2`, `chief_enabled` is `false`, and a `submit` passes all `A0` checks with `risk in {low, medium}`, `diff_loc <= 350`, zero taint, zero protected perimeter paths, and `audit_sampled == false`
- **THEN** Desk executes `A2` acceptance with `actor = "system:green_autopilot"` and records the full `gate_snapshot` in `autonomy_audit_log`

### Requirement: Operator-Only Override of Delegated A1/A2 Decisions and Trust Calibration

Component `desk` SHALL expose Operator-only `POST /api/coordinator/autonomy/override` (`403 Forbidden` for agents and connectors) to reverse delegated `A1` and `A2` decisions and record `overridden` status, and SHALL compute deterministic trust-calibration metrics (`agreement_rate`, `override_rate`, `delegated_count`, advisory `suggested_level`) in `GET /api/coordinator/autonomy` without automatic `control_level` escalation.

#### Scenario: Operator overrides a Coordinator A1 or A2 decision
- **WHEN** an operator posts a valid override request to `POST /api/coordinator/autonomy/override` for an `auto_executed` `A1` or `A2` decision
- **THEN** Desk updates the underlying decision transactionally, marks the audit entry and linked `gate_decision` card `overridden`, records `override_reason`, and publishes an immediate SSE update

#### Scenario: Trust calibration surfaces suggested_level without auto-escalating control_level
- **WHEN** `GET /api/coordinator/autonomy` returns calibration metrics showing a high `agreement_rate` and low `override_rate` across `delegated_count` decisions
- **THEN** the response includes `agreement_rate`, `override_rate`, `delegated_count`, and an advisory `suggested_level` hint while `coordinator_settings.control_level` remains unchanged until an explicit Operator `PUT /api/coordinator/autonomy` call
