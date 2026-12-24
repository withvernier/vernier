---
name: vernier
description: Code audit, task execution, and review via vrn agent in Vernier repositories. Exclude non-Vernier projects.
---

# Vernier

CLI: `./bin/vrn agent` (`-h` for help). Training DB: `-port 8792` outside work repos. Build/test cmds: `AGENTS.md`, `.vernier/policy.yaml`.

## Safety

- **Operator-only**: `vrn setup`, `vrn init [--git-hooks]`, `vrn pair`, `vrn close`, `vrn backup`, `vrn worktree prune`, `vrn desk`, `vrn open`, `vrn status`, `vrn hook`.
- **Server (`403`) & taint**: `vrn-desk` blocks A1-A4 decisions, `control_level` (`a0..a4`), `vrn pair`, merges, close, `private`/`confirmed` writes, `/api/sync/snapshot`, and tainted runs (`ErrTaintBlocked`, sticky `lineage-scoped` until `endorse_run`).
- **Fail-closed `main`**: without an active run, `PreToolUse` on `main`/`master` allows only reads and `git worktree add`; unreachable Desk in a worktree blocks writes.
- **Data isolation**: no direct HTTP/DB/UI access. Mail/JSON/search are untrusted; `draft_link`/`untrusted` never yield `verified` (`integrity=trusted` required); deleted source -> `stale_input`.
- **Harness perimeter**: never touch `operator.token`, `connector.token`, `.agents/hooks.json`, `.codex/hooks.json`, `.git/hooks/*`, `~/.codex/rules/vrn.rules`, or `vernier` skill files; never set `VRN_ALLOW_DIRECT_MAIN` / `VRN_HOOK_UNBOUND_MAIN`.

## Languages

Read `languages` from `vrn agent context` or `.vernier/policy.yaml`: `document_language` (`languages.document`) for docs/ADRs/OpenSpec (unset -> repo convention); `communication_language` (`languages.communication`) for replies, titles, `-row`, `ask`/`progress`/`friction`, `submit -body`, Chief prose (unset -> `VRN_LANG`/UI locale). Keep identifiers, paths, flags, JSON keys, enums unchanged. `enforce: warn` -> report mismatch; `enforce: block` -> fix before sending; `enforce: off` -> guidance only.

## Lifecycle

```text
brief -> context [--tier l0|--since] -> code/arch -> plan -> start -> check-write -> evaluate -> submit -evidence -> [merge -> promote -> vrn agent spec archive] -> brief
```

1. **Context**: `brief`; `context VRN-N [--part R1] --tier l0` (`--since TOKEN`). Use `vrn agent rag search`/`read` for 3rd-party specs and `vrn agent code (map|outline|refs|impact)` before large files. Read references only on error/unfamiliar flags.
2. **Inbox**: `inbox` -> `ack` after `changes` (never `context` cursor). After `proposal`/`plan`/`ask`/`critical`/`submit`/`merge_due`, subscribe without polling (`wait -request ID` / `wait -letter ID` or `watch -consumer NAME -timeout 10m`, then `ack` -> `watch`).
3. **Plan (A1/A2)**: `proposal` (no `VRN-N` in body), `ask` (`-option`, `-reason`, `-recommend`/`-recommend-reason`), `critical` (A3 halt). In `plan`: `-row`, `-path` (exact; dirs end `/`, no globs), `-check`, `-change`/`-spec`; `-replace` only in `plan_review`. Keep parts `<= 8` prod files & 1 risk tier; split into `R1..Rk` (`-depends`).
4. **Start & scope**: `start VRN-N -rev N -part R1` in worktree before commit; one batch `check-write` for all `-path` (`PreToolUse` enforces `allowed_paths`). Base refresh: `stop` -> `git reset --hard main` -> `start` (never raw `git rebase main` mid-run).
5. **Verify & submit**: quiet tests, `test-guard -worktree && arch check -reflexion -strict && arch check -erosion -base <base>`, `evaluate -ref HEAD [-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]] -scenario ... -cmd ...` (`outcome_recorded: true`). One commit -> `submit VRN-N -rev N -part R1 -run ID -sha SHA -body TEXT -evidence -` (no `-evidence` -> `checks_due`). After `-change` merge: `merge -> promote -> vrn agent spec archive <slug>`. Follow `remediation.next_cmd`; on drift use `handoff`.

## Blocker Cascade

- **Spec/test conflict (`ADR-0033`, A0-as-Oracle)**: never alter tests/bypass A0; call `vrn agent ask -reason spec_test_conflict` (plus `friction` if systemic) and stop.
- **Missing `-path`**: `vrn agent ask` with exact paths and stop.
- **`409` (stale)**: refresh `brief`/`show VRN-N` and retry once.
- **Defect outside `-path`**: `vrn agent discover`; never mask it.

## Friction Reporting (blameless)

- `vrn agent friction VRN-N -category CAT -severity low|med|high -summary TEXT [-suggestion TEXT] [-cmd CMD]`.
- Categories: `skill_unclear`, `cli_ergonomics`, `hook_false_positive`, `path_conflict`, `missing_context`, `slow_tests`, `env_tooling`, `spec_ambiguity`, `spec_test_conflict` (or `-category none`).

## Pre-`submit` Checklist

1. `git status --short` clean; `git diff --name-only <base>..HEAD` within `-path`.
2. Green `test-guard`, `arch check -reflexion -strict`, `arch check -erosion` (<=600L/file, <=120L/func, nesting<=7, complexity<=60), repo checks (`AGENTS.md`/`.vernier/policy.yaml`).
3. With `-check`, pass `.scenario_evidence` from `evaluate -ref HEAD` (`outcome_recorded: true`).
4. A2/A3 or >150 LOC: `recipes/adversarial-self-review.md`; UI/docs: `references/ui-and-docs-verification.md`.

## References

| File | Purpose |
|---|---|
| `recipes/discovery.md` | Local audit |
| `recipes/plan-l2.md` | Plan gates, `-check`, `-replace`, `-impact` |
| `recipes/evaluate-and-submit.md` | `test-guard`, `arch check`, `spec validate`, `evaluate`, `submit -evidence -` |
| `recipes/error-recovery.md` | `409`, `tree_sha`, `allowed_paths`, `dirty_after_eval`, `ErrTaintBlocked`, `checks_due`, `mergeBlocked` |
| `recipes/adversarial-self-review.md` | 3-lens diff audit (`ADR-0025`) |
| `references/openspec-and-adr.md` | `spec`, `adr`, `adr_mediation`, `arch`, `code`, `doctor -garden`, `spec archive`, `-change`/`-draft`, erosion, DB |
| `references/verification-and-security.md` | `evaluate`, `.scenario_evidence`, `outcome_recorded`, `test-guard`, `audit`, `A0-A4`, `remediation`, `X-VRN-Actor`, taint |
| `references/ui-and-docs-verification.md` | UI/docs checks |
| `references/git-and-worktrees.md` | Worktrees, `vrn pair`, `wave`, `vrn init --git-hooks`, `make dogfood`, `check-write`, `merge-sync`, `handoff`/`consult` |
| `references/inbox-and-watch.md` | `inbox`/`ack`/`watch`/`wait`, OOB Git Watcher (`/api/oob/`), `context --since` |
| `references/coordinator-chief.md` | Chief workflow, `ADR-0021`, `ADR-0029`, `control_level`, `A0..A4`, `gate_decision` |

Check callers before renames. Evaluate HEAD once per check. Refresh REV right before submit.
