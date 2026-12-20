# worktree-git Delta Specification (control-level-and-a-gates)

## ADDED Requirements

### Requirement: A4 Local Git Integration Delegation With Veto Window and Atomic 1-Click Undo

Components `desk`, `gitcheck`, and `model` SHALL allow `A4` local Git integration (`merge_result`) delegation only when `control_level == "a4"`, all `A0` checks and `merge_checks` pass, `dirty_paths` is empty, and no `A3` or audit-sampling blocker applies, always entering `veto_pending` for the configured veto window and preserving `pre_merge_sha` for atomic 1-click Undo.

#### Scenario: Allowed A4 merge_result enters veto_pending and can be vetoed or undone
- **WHEN** `control_level` is `a4` and a green `merge_result` `gate_decision` passes `EvaluateControlGate` with clean target branch
- **THEN** Desk marks the card and `autonomy_audit_log` entry `veto_pending` for `merge_veto_seconds`, cancels without modifying target branch if Operator invokes `POST /api/coordinator/autonomy/veto`, or executes the merge after expiry while retaining `pre_merge_sha` for `POST /api/coordinator/autonomy/undo`

#### Scenario: A4 merge_result is blocked when control_level is below a4 or target branch is dirty
- **WHEN** `control_level` is `a2` or target branch has non-empty `dirty_paths` or failed `merge_checks`
- **THEN** `EvaluateControlGate` blocks `A4` execution, leaves the `gate_decision` card `pending` with explicit blockers, and performs no Git branch update
