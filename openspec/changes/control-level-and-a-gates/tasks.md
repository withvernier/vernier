# Tasks: Approval Gates (A0-A4), Unified Control Level, and Coordinator-Delegated Decisions

## R1 - ADR-0029 and OpenSpec Delta (VRN-561)
- [x] Author `docs/adr/ADR-0029-control-level-and-a0-a4-gates.md` (status `accepted`) covering two-scale disambiguation (`L0-L2` vs `A0-A4`), unified `control_level` (`a0 | a1 | a2 | a4`), non-delegable `A3` invariant, legacy compatibility mapping, Chief Coordinator `gate_decision` delegation, fail-closed fallback, `override` + SSE worker notification, trust calibration, and migration plan.
- [x] Register `ADR-0029` in `docs/adr/README.md` (29 ADRs: 13 `accepted`, 16 `proposed`).
- [x] Create `openspec/changes/control-level-and-a-gates/{proposal.md,design.md,tasks.md}` and delta specs under `openspec/changes/control-level-and-a-gates/specs/{work-review,agent-inbox,mail,worktree-git}/spec.md`.
- [x] Verify `vrn agent spec validate`, `vrn agent spec validate control-level-and-a-gates`, `vrn agent test-guard -base main -head HEAD`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion -base main`, and `vrn agent evaluate`.

## R2 - Database Migration 028, Backend Engine, Chief Coordinator Delegation, and CLI (VRN-561)
- [ ] Add migration 028 in `internal/desk/sql/migrations/` and update `sqlc` queries: `coordinator_settings.control_level`, `coordinator_action_card` `gate_decision` kind + `auto_executed` / `veto_pending` / `overridden` statuses, `autonomy_audit_log` (`card_id`, `followed_recommendation`, `override_reason`, `overridden_at`, `A1`/`A2`/`A4` stages), `ask` recommendation columns, and `validate_answer()` trigger support for `coordinator:chief`.
- [ ] Implement server-verified `EvaluateControlGate` with `a0 | a1 | a2 | a4` control levels, non-delegable `A3` invariant, legacy normalization (`strict/semi_auto/green_autopilot`, `L0..L4 -> A0..A4`), and fail-closed fallback when Chief is disabled.
- [ ] Extend `CoordinatorTurnPacket` with IFC-filtered `pending_decisions` and `safety.control_level`, add `gate_decision` schema validation in `internal/coordinator/`, and implement always-persist + server-verified `coordinator:chief` execution in `internal/desk/`.
- [ ] Add optional `-recommend` and `-recommend-reason` flags to `vrn agent ask` in `internal/agentcli/` with option validation.
- [ ] Implement Operator-only `POST /api/coordinator/autonomy/override` (`403 Forbidden` for agents) with immediate Desk SSE notification to workers, plus deterministic trust-calibration metrics (`agreement_rate`, `override_rate`, `delegated_count`, non-binding `suggested_level`).
- [ ] Execute Go/CLI/OpenSpec hard-cut from `L0..L4` approval gates to `A0..A4` while preserving `--tier l0|l1|l2`.

## R3 - OpenAPI, Web UI, macOS, 9 i18n Catalogs, and Documentation
- [ ] Regenerate OpenAPI types and update `web/src/api/` client contracts for `control_level`, `gate_decision`, `override`, and calibration metrics.
- [ ] Add top-bar Control Level switcher (`A0 | A1 | A2 | A4`, locked `A3` indicator), inline `gate_decision` cards in Chief chat, Coordinator attribution badges, 1-click Override / Veto / Undo controls on Task Stream and EntitySheet, and calibration summary widget.
- [ ] Update `macos/` shell controls, all 9 i18n catalogs (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`), repository documentation, and built-in Vernier skill references from `L0..L4` approval gates to `A0..A4` while preserving `--tier l0|l1|l2`.

## Verification
- [ ] Run Go race tests across `internal/desk/`, `internal/coordinator/`, `internal/agentcli/`, `internal/gitcheck/`, and `internal/openspec/` covering all `A0..A4` gate invariants, `A3` non-delegability, IFC exclusion, `override` SSE delivery, and `403` boundaries.
- [ ] Run Web UI unit tests, TypeScript check, i18n 9-locale key/placeholder parity tests, and headless Chrome visual checks for the top-bar switcher and inline `gate_decision` cards.
