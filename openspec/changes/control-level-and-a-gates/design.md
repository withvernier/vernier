# Design: Approval Gates (A0-A4), Unified Control Level, and Coordinator-Delegated Decisions

## 1. Architecture and C4 Component Boundaries

```mermaid
flowchart LR
  subgraph CLI["agent (CLI)"]
    ASK["vrn agent ask\n-option / -recommend / -recommend-reason"]
    TIER["vrn agent context --tier l0|l1|l2\n(Context Disclosure ONLY)"]
  end

  subgraph COORD["coordinator (Contour 2)"]
    PKT["CoordinatorTurnPacket <= 16 KiB\npending_decisions (IFC-filtered)\nsafety.control_level"]
    CHIEF["Chief Coordinator\nEmits gate_decision Action Cards"]
  end

  subgraph DESK["desk + model + gitcheck"]
    PERSIST["Always persist\ncoordinator_action_card"]
    GATE["Server-verified EvaluateControlGate\n(DB + Git + Evaluator truth;\nA3 hard-locked to Operator)"]
    EXEC["Execute as coordinator:chief\n(or system:green_autopilot fallback for A2/A4)"]
    HOLD["Keep card pending\nwith explicit blockers"]
    AUD["autonomy_audit_log\ncard_id + followed_recommendation\n+ calibration metrics"]
    OVR["POST /api/coordinator/autonomy/override\n(Operator-only 403 for agents)"]
    SSE["Immediate Desk SSE\nnotify active/watching workers"]
  end

  subgraph UI["ui-desk + ui-hq + ui-api + ui-kit + macos-shell"]
    SW["Top-bar Control Level switcher\nA0 | A1 | A2 | A4 (A3 locked)"]
    CARDS["Inline gate_decision cards +\nStream/EntitySheet attribution +\n1-click Override / Veto / Undo"]
  end

  ASK --> PERSIST
  PKT --> CHIEF --> PERSIST --> GATE
  GATE -- "allowed" --> EXEC --> AUD --> SSE
  GATE -- "blocked / A3 / sampled" --> HOLD --> AUD
  SW --> GATE
  CARDS --> OVR --> AUD --> SSE
```

### C4 Boundaries

- All changes stay within existing C4 components declared in `openspec/architecture.yaml`: `agent`, `desk`, `coordinator`, `model`, `gitcheck`, `spec-catalog`, `ui-kit`, `ui-api`, `ui-desk`, `ui-hq`, `macos-shell`, and `skill-catalog`.
- Chief Coordinator (`coordinator`) remains strictly unprivileged (`X-VRN-Actor: agent`); it never mutates domain tables directly or bypasses `EvaluateControlGate`.
- `desk` and `model` own authoritative state verification, PostgreSQL trigger enforcement (`validate_answer()`), audit logging, veto window execution, override handling, and SSE fan-out.

## 2. Two-Scale Disambiguation and Legacy Compatibility

1. **Context Disclosure Tiers (`L0 / L1 / L2`):**
   - Strictly scoped to `--tier l0|l1|l2` in `vrn agent context`, material selection, and OpenSpec tier documentation.
   - Never mapped to `A0..A2`.
2. **Approval Gates (`A0 / A1 / A2 / A3 / A4`):**
   - `A0`: Deterministic machine checks (tests, `test-guard`, `spec validate`, `reflexion`, `erosion`, `evaluate`, plan preflight).
   - `A1`: Clarifications (`ask` with structured options + optional `-recommend` / `-recommend-reason`) and low-risk local `proposal` triage.
   - `A2`: Plan approval (`plan`) and green part acceptance (`submit` when `A0` is 100% green).
   - `A3`: Critical blockers, high-risk changes, protected security perimeter paths, active IFC taint, quarantined untrusted intake, destructive actions. Permanently locked to the human Operator.
   - `A4`: Local Git integration and merge (`merge_result` / PR) with configurable veto window (`veto_pending`) and atomic 1-click Undo (`pre_merge_sha`).
3. **Control Level Enum and Compatibility Normalization:**
   - Canonical `control_level` values: `a0`, `a1`, `a2`, `a4`. `a3` is rejected as an invalid control level.
   - Legacy `autonomy_mode` mapping: `strict <-> a0`, `semi_auto <-> a2`, `green_autopilot <-> a4`. For `control_level = a1`, any legacy `autonomy_mode` response mirror emits `strict` so older readers never assume `A2` auto-acceptance.
   - Legacy stage strings `L0..L4` are normalized to `A0..A4` on input; canonical storage and API responses emit `A0..A4`.

## 3. Coordinator-Delegated `gate_decision` Pipeline

1. **Packet Construction (`internal/coordinator/` + `internal/desk/`):**
   - `CoordinatorTurnPacket` remains bounded at `<= 16 KiB` and adds `pending_decisions` (bounded slice of open `A1`, `A2`, `A4` decision summaries) and `safety.control_level`.
   - Any record with `confidentiality == "private"` or raw `integrity == "untrusted"` body is structurally excluded prior to serialization.
2. **Card Schema and Always-Persist Rule:**
   - `ChiefTurnOutputSchema` adds card kind `gate_decision` with required `proposed_action.decision_kind` in `{answer_question, accept_proposal, approve_plan, approve_submit, merge_result}`.
   - Every valid `gate_decision` card is persisted in `coordinator_action_card` before `EvaluateControlGate` runs.
   - `followed_recommendation` (boolean or null when no worker recommendation existed) is computed server-side by comparing the chosen option in `proposed_action` against the persisted worker `recommended_option`.
3. **Server-Verified `EvaluateControlGate`:**
   - Evaluates exclusively against authoritative DB/Git/Evaluator inputs: `control_level`, required gate (`A1 | A2 | A3 | A4`), server-computed `RiskTier`, protected security perimeter check (`internal/desk/riskpath`), active task/run IFC taint, `diff_loc <= 350`, deterministic `audit_sample_pct` bucket, `A0` checks (`evaluate` + `tree_sha` + `test-guard` + `reflexion` + `erosion` + preflight), `merge_checks`, `dirty_paths`, open `A3` blockers, and ingress integrity.
   - LLM self-reported `risk_level` cannot downgrade risk or bypass any blocker.
   - Allowed `A1`/`A2`: executes with `actor = "coordinator:chief"`, marks card `auto_executed`, inserts `autonomy_audit_log` linked to `card_id` and `followed_recommendation`.
   - Allowed `A4`: queues merge with `status = "veto_pending"` and `veto_until`, marking card `veto_pending`, then executes merge if unvetoed or cancels cleanly on Operator Veto.
   - Blocked: keeps card `pending` with structured `blockers` and logs `escalated` or `audit_sample` in `autonomy_audit_log`.
4. **Fail-Closed Fallback When Chief Is Disabled:**
   - When `chief_enabled == false`, `A1` never auto-executes and stays Operator-only.
   - Green `A2` and `A4` may still run deterministic `EvaluateControlGate` fallback under `actor = "system:green_autopilot"` with full `autonomy_audit_log` visibility, audit sampling, veto window, and Undo.

## 4. Reversibility, Visibility, and Trust Calibration

1. **Operator-Only Override (`POST /api/coordinator/autonomy/override`):**
   - Rejects `agent` and `connector` actors with `403 Forbidden`.
   - Reverses delegated `A1`/`A2` decisions transactionally (updating the decision record, marking the audit entry and linked `gate_decision` card `overridden`, persisting `override_reason` and `overridden_at`).
   - Publishes an immediate Desk SSE event (`kind = "autonomy"` and task/mail decision event) so active or `watch`/`wait`-subscribed workers observe the new Operator decision immediately.
2. **Trust-Calibration Metrics:**
   - Computed deterministically from `autonomy_audit_log` rows: `delegated_count`, `override_rate`, `agreement_rate`, and advisory `suggested_level`.
   - Never mutates `coordinator_settings.control_level` automatically.
3. **UI, macOS, and i18n Surfaces:**
   - Top bar renders the `A0 | A1 | A2 | A4` Control Level switcher with `A3` locked indicator.
   - Chief chat displays `gate_decision` cards inline; Task Stream and EntitySheet show Coordinator attribution badges and 1-click Override / Veto / Undo controls.
   - Hard-cut `L0..L4 -> A0..A4` applies across OpenAPI, Web UI, macOS shell, all 9 i18n catalogs (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`), and documentation while preserving `--tier l0|l1|l2`.
