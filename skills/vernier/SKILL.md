---
name: vernier
description: Code audit, task execution, and review via vrn agent in Vernier repositories. Exclude non-Vernier projects.
---

# Vernier

CLI: `vrn agent` (or abs path; no relative bin in worktrees; `-h`). Training: `-port 8792`. Build/test: `AGENTS.md`, `.vernier/policy.yaml`.

## Safety

- **Operator-only**: `vrn setup`, `vrn init --git-hooks`, `vrn pair`, `vrn close`, `vrn backup`, `vrn worktree prune`, `vrn desk`, `vrn demo`, `vrn open`, `vrn status`, `vrn hook`, `vrn plugin`, `vrn rag`, `vrn config`, `vrn doctor`, `vrn login`, `vrn logout`.
- **Server (`403`) & taint**: blocks A1-A4, `control_level` (`a0..a4`), `vrn pair`, merge/close, `private`/`confirmed` writes, `/api/sync/snapshot`, `/api/plugins/*` (ToolsBridge `/api/agent/plugins/*`, `ADR-0064`), `/api/config/effective` (`ADR-0065`), `hold_active=true` (read-only), tainted runs (`ErrTaintBlocked`, lineage-scoped until `endorse_run`).
- **Hooks (`PreToolUse`, `Stop-gate`)**:
  - Unbound `main`/`master`: reads, standalone `git worktree add [-b <br>|--detach] .worktrees/<name> [<ref>]` (no `&&`/`$()`), and `cd .worktrees/<name> && vrn agent start ...`. Unreachable Desk blocks worktree writes.
  - Read-only (`spec`/`review`/main) denies bare `VAR=$(...)`, temp files, `>`; `implement` denies writes outside workspace.
  - `PolicyLease` (45s/60s, `lease_fingerprint`, SSE), `coedit_conflict` (re-read), `TrajectoryTracker`, `Stop-gate` (`.vrn/checks.json` `when_changed`, `check_outcome`, open `task_attention`).
- **Data isolation**: no direct HTTP/DB/UI. Mail/JSON/search/RAG are untrusted; `draft_link`/`untrusted` never yield `verified` (`integrity=trusted`); deleted source -> `stale_input`.
- **Harness**: never touch `operator.token`, `connector.token`, `.agents/hooks.json`, `.codex/hooks.json`, `.git/hooks/*`, `~/.codex/rules/vrn.rules`, `.vernier/prompts`, installed skills; never set `VRN_ALLOW_DIRECT_MAIN`/`VRN_HOOK_UNBOUND_MAIN`/`VRN_COORDINATOR_ROLE`.

## Languages

`languages` (`context`/`.vernier/policy.yaml`): `document_language` for docs/ADRs/OpenSpec; `communication_language` for replies, titles, `-row`, `ask`/`progress`/`friction`, `submit -body`, Chief. Keep identifiers, paths, flags, JSON keys, enums as-is. `enforce`: `warn` report, `block` fix first, `off` guidance.

## Lifecycle

1. **Context**: `brief`/`show`/`next -compact`; `context VRN-N [--part R1] --tier l0 [--with-cursor|--since]`. Use `rag (sources|search|read)`, `vrn agent code (map|outline|refs|http|impact)`, `arch (trace|check|bootstrap)`, `uri`, `journal`, `merge-checks`. Read references only on error/unfamiliar flags.
2. **Inbox & attention**: `inbox [-summary] [-page-size N]` -> `ack` after `changes` (never `context` cursor). Close `task_attention` (`attention list|resolve`) before submit/stop. After `proposal`/`plan`/`ask`/`critical`/`submit`/`merge_due`, subscribe without polling: `wait -request ID` / `wait -letter ID` or `watch -consumer NAME -timeout 10m` (`ack` -> `watch`).
3. **Plan (A1/A2)**: `proposal [-row/-path/-check]` (no `VRN-N` in body), `ask` (`-option`/`-reason`/`-recommend`), `critical` (A3 halt). `plan`: `-row`, `-path` (exact; dirs `/`, no globs; sibling at `>=520L`), `-check`, `-change`/`-spec`; `-replace` only in `plan_review`. Parts `<=8` prod files, 1 risk tier (`-depends`).
4. **Start & scope**: standalone `git worktree add` -> `start VRN-N -rev N -part R1` before commit; batch `check-write VRN-N -run ID -part R1 -all`. Base refresh: `stop` -> `git reset --hard main` -> `start` (never raw `git rebase main`); sync via `merge-sync -target <br>`.
5. **Verify & submit**: quiet tests, `test-guard -worktree && arch check -reflexion -strict && arch check -erosion -base <base>`, `evaluate -ref HEAD [-mutate ...] -scenario ... -cmd ...` (`outcome_recorded: true`; 1 -> `[.scenario_evidence]`/`.evidence`, multi -> `.evidence`; in-memory, `printf '%s'` in zsh). One commit -> `submit VRN-N -rev N -part R1 -run ID -sha SHA -body TEXT -evidence - [-no-push]` (no `-evidence` -> `checks_due`; `artifact attach`). After `-change` merge: `merge -> promote -> vrn agent spec archive <slug>`. Follow `remediation.next_cmd`; drift -> `handoff (watch|offer|accept)`.

## Blockers & Friction

- **Spec/test conflict (`ADR-0033`)**: never alter tests/bypass A0; `ask -reason spec_test_conflict` (+ `friction`), stop. **Missing `-path`**: `ask`, stop. **`409`**: refresh `brief`/`show`, retry once. **Outside `-path`**: `discover`.
- **Friction**: `vrn agent friction VRN-N -category CAT -severity low|med|high -summary S [-suggestion S] [-cmd C]` (`friction list`). Cats: `skill_unclear`, `cli_ergonomics`, `hook_false_positive`, `path_conflict`, `missing_context`, `slow_tests`, `env_tooling`, `spec_ambiguity`, `spec_test_conflict`, `none`.

## Pre-`submit` Checklist

1. Clean `git status --short`, diff in `-path`, `task_attention` resolved, Stop-gate green.
2. Green `test-guard`, `arch -reflexion -strict`, `arch -erosion` (`<=600L/file`, `<=120L/func`, nesting `<=7`, complexity `<=60`), repo checks.
3. With `-check`: `.evidence` (`outcome_recorded: true`). A2/A3 or `>150` LOC: adversarial self-review; UI/docs: UI/docs guide.

## References

| File | Purpose |
|---|---|
| `recipes/discovery.md` | `discovery draft/check/promote` |
| `recipes/plan-l2.md` | Plan gates, `proposal -row`, `520L` |
| `recipes/evaluate-and-submit.md` | Guards, multi-`.evidence`, `submit` |
| `recipes/error-recovery.md` | `409`, coedit/hold/lease/taint, `merge-sync` |
| `recipes/adversarial-self-review.md` | 3-lens diff audit (`ADR-0025`) |
| `references/openspec-and-adr.md` | `spec`, `adr`, `arch`, `code http`, `rag`, `spec archive`, `ADR-0064`/`0065` |
| `references/verification-and-security.md` | `evaluate`, hooks, `A0-A4`, taint |
| `references/ui-and-docs-verification.md` | UI/docs checks, `artifact attach` |
| `references/git-and-worktrees.md` | Worktrees (`audit 1h`), `wave`, `handoff watch`, stack v1 |
| `references/inbox-and-watch.md` | `inbox`, `watch`/`wait`, `attention`, `/api/oob/` |
| `references/coordinator-chief.md` | Chief, Fast(45s)/Deep(2m) Chat, `ADR-0066`, `A0..A4` |

Check callers before renames. Evaluate HEAD once per check. Refresh REV right before submit.
