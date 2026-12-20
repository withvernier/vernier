---
task: VRN-561
adrs: [ADR-0029]
---

# Approval Gates (A0-A4), Unified Control Level, and Coordinator-Delegated Decisions

## Why

1. **Scale collision between `L0-L2` context tiers and `L0-L4` approval gates:** using `L0..L2` simultaneously for progressive context disclosure (`--tier l0|l1|l2`) and for review/clarification gates creates persistent ambiguity in CLI flags, API payloads, UI badges, and documentation.
2. **Missing delegation path for routine `A1` clarifications:** under the legacy Autonomy Dial (`strict / semi_auto / green_autopilot`), routine worker `ask` questions and low-risk internal proposals always stall on human input even when workers provide structured recommendations and Chief Coordinator holds full project context.
3. **Opaque silent auto-accept without Coordinator ownership or `A1`/`A2` reversal:** `system:green_autopilot` approvals bypassed Chief Coordinator's visible Action Card stream and lacked an operator-only `override` API with immediate SSE notification to active/watching workers.
4. **Hard non-delegable safety boundary:** critical blockers, high-risk diffs, protected security perimeter paths, active IFC taint, quarantined untrusted ingress, and destructive actions (`A3`) must remain structurally locked to the human Operator with zero selector affordance that suggests `A3` can be unlocked.

## What Changes

- Accept [ADR-0029](../../../docs/adr/ADR-0029-control-level-and-a0-a4-gates.md) and register it in `docs/adr/README.md` (29 ADRs total).
- Disambiguate two non-overlapping scales across the entire stack:
  - `L0 / L1 / L2`: Context Disclosure Tiers (`--tier l0|l1|l2`) only (unchanged).
  - `A0 / A1 / A2 / A3 / A4`: Approval Gates only (`A0` machine checks, `A1` clarifications and low-risk internal intake, `A2` plan approval and green part acceptance, `A3` Operator-only safety boundary, `A4` local Git integration/merge with veto window and 1-click Undo).
- Replace `autonomy_mode` (`strict / semi_auto / green_autopilot`) with unified `control_level` (`a0 | a1 | a2 | a4`), omitting `A3` from the selectable enum, while preserving legacy compatibility normalization (`strict <-> a0`, `semi_auto <-> a2`, `green_autopilot <-> a4`, `L0..L4 -> A0..A4`).
- Add Coordinator-delegated decision workflow:
  - `vrn agent ask` optional `-recommend` and `-recommend-reason` flags.
  - Bounded `pending_decisions` (structurally excluding `private` and raw `untrusted` bodies per IFC) and `safety.control_level` in `CoordinatorTurnPacket`.
  - Structured `gate_decision` Action Cards (`answer_question`, `accept_proposal`, `approve_plan`, `approve_submit`, `merge_result`) always persisted before server-verified `EvaluateControlGate`.
  - Fail-closed fallback when Chief is disabled (`A1` stays Operator-only; green `A2`/`A4` can use deterministic fallback with full audit log).
- Add Operator-only `POST /api/coordinator/autonomy/override` for reversing `A1`/`A2` decisions with immediate Desk SSE notification to workers, plus trust-calibration metrics (`agreement_rate`, `override_rate`, `delegated_count`, non-binding `suggested_level` without silent escalation).
- Define delta specifications for `work-review`, `agent-inbox`, `mail`, and `worktree-git`.

## Impact

- Affected existing C4 components in `openspec/architecture.yaml`: `agent`, `desk`, `coordinator`, `model`, `gitcheck`, `spec-catalog`, `ui-kit`, `ui-api`, `ui-desk`, `ui-hq`, `macos-shell`, `skill-catalog`.
- No new C4 components or new edges in `openspec/architecture.yaml` are required.
- Part R1 (`VRN-561`) changes contract documentation only (`docs/adr/` and `openspec/changes/control-level-and-a-gates/`); migration 028, Go runtime, CLI, OpenAPI, UI, macOS, and 9-locale i18n hard-cut are tracked in `tasks.md`.
