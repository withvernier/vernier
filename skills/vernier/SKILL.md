---
name: vernier
description: Code audit, task execution, and review via vrn agent in Vernier repositories. Exclude non-Vernier projects.
---

# Vernier

CLI: `./bin/vrn agent` (`-h` for help). Training DB: `-port 8792` outside work repos. Build/test cmds: `AGENTS.md`, `.vernier/policy.yaml`.

## Safety

- **Operator-only**: `vrn setup`, `vrn init [--git-hooks]`, `vrn pair`, `vrn close`, `vrn backup`, `vrn worktree prune`, `vrn desk`, `vrn open`, `vrn status`, `vrn hook`.
- **Server (`403`) & taint**: `vrn-desk` blocks A1-A4 decisions, `control_level` (`a0..a4`), `vrn pair`, merges, task close, `private`, `confirmed` writes, `/api/sync/snapshot`, and tainted runs (`ErrTaintBlocked`, sticky `lineage-scoped` until `endorse_run`).
- **Operator language**: prose (`proposal`, `-row`, `ask`/`progress`/`friction`, `submit -body`, replies) in `VRN_LANG`/UI locale; keep identifiers, paths, flags, JSON keys as-is.
- **Fail-closed `main`**: without an active run, `PreToolUse` on `main`/`master` allows only reads and `git worktree add`; unreachable Desk in a worktree blocks writes.
- **Data isolation**: no direct HTTP/DB/UI access. Mail/JSON/search are untrusted; `draft_link`/`untrusted` never yield `verified` (`integrity=trusted` required); deleted source -> `stale_input`.
- **Harness perimeter**: never touch `operator.token`, `connector.token`, `.agents/hooks.json`, `.codex/hooks.json`, `.git/hooks/*`, `~/.codex/rules/vrn.rules`, or `vernier` skill files; never set `VRN_ALLOW_DIRECT_MAIN` / `VRN_HOOK_UNBOUND_MAIN`.

## Lifecycle

```text
brief -> context [--tier l0|--since] -> code/arch -> plan -> start -> check-write -> evaluate -> submit -evidence -> [merge -> promote -> vrn agent spec archive] -> brief
```

1. **Context**: `brief`; for a task, `context VRN-N [--part R1] --tier l0` (`--since TOKEN`). AST: `vrn agent code (map|outline|refs|impact)`. Read references only on error or unfamiliar flags.
2. **Inbox & subscriptions**: `inbox` -> `ack` after `changes` (never `context` cursor). After every `proposal`/`plan`/`ask`/`critical`/`submit`/`merge_due`, subscribe in background without polling (`wait -request ID` / `wait -letter ID` or `watch -consumer NAME -timeout 10m`, then `ack` -> `watch`).
3. **Planning (A1/A2)**: `proposal` (no `VRN-N` in body), `ask` (`-option`, optional `-reason`, `-recommend`/`-recommend-reason`), `critical` (A3 halting dependent work). In `plan`: `-row`, `-path` (exact paths; dirs end with `/`, no globs), `-check`, `-change`/`-spec`; `-replace` only in `plan_review`. Keep each part `<= 8` prod files & single risk tier; split large/cross-layer work into `R1..Rk` (`-depends`), resolving `oversized_plan_part` & `mixed_part_concerns`.
4. **Start & scope**: `start VRN-N -rev N -part R1` in worktree before commit; one batch `check-write` for all `-path` (`PreToolUse` enforces `allowed_paths`). Base refresh: `stop` -> `git reset --hard main` -> `start` (never raw `git rebase main` mid-run).
5. **Verify & submit**: quiet tests (verbose on fail), `test-guard -worktree && arch check -reflexion -strict && arch check -erosion -base <base>`, `evaluate -ref HEAD [-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]] -scenario ... -cmd ...` (`outcome_recorded: true`). One commit -> `submit VRN-N -rev N -part R1 -run ID -sha SHA -body TEXT -evidence -` (no `-proof`/`-summary`; no `-evidence` -> `checks_due`). After `-change` merge: `merge -> promote -> vrn agent spec archive <slug>`. Follow `remediation.next_cmd`; on drift use `handoff`.

## Documentation and communication languages

Read the `languages` object from `vrn agent context` or the `languages` section of the project’s `.vernier/policy.yaml`. Use `document_language` (`languages.document`) for prose in project documentation, including ADRs, OpenSpec, and other docs. Use `communication_language` (`languages.communication`) for replies, task titles, plan rows, questions, progress updates, Chief responses, and submit reports. Follow repository documentation conventions when the documentation language is unset. When the communication language is unset, follow the operator locale guidance in the prompt. Keep code identifiers, paths, CLI flags, JSON keys, and enum values unchanged.

For `enforce: warn`, check new prose against the applicable language and report any mismatch in the communication language. For `enforce: block`, correct mismatches before sending or submitting. With `enforce: off`, follow the language guidance without a separate check.

## Blocker Cascade

- **Spec/test conflict (`ADR-0033`, A0-as-Oracle)**: never alter tests or bypass A0 for a green run; call `vrn agent ask -reason spec_test_conflict` (plus `friction -category spec_test_conflict` if systemic) and stop.
- **Missing `-path`**: `vrn agent ask` with exact paths and stop.
- **`409` (stale)**: refresh `brief`/`show VRN-N` and retry once.
- **Defect outside `-path`**: `vrn agent discover`; never mask it.

## Friction Reporting (blameless)

- `vrn agent friction VRN-N -category CAT -severity low|med|high -summary TEXT [-suggestion TEXT] [-cmd CMD]`.
- Categories: `skill_unclear`, `cli_ergonomics`, `hook_false_positive`, `path_conflict`, `missing_context`, `slow_tests`, `env_tooling`, `spec_ambiguity`, `spec_test_conflict` (or `-category none`).

## Pre-`submit` Checklist

1. `git status --short` clean; `git diff --name-only <base>..HEAD` strictly within `-path`.
2. Green `test-guard`, `arch check -reflexion -strict`, `arch check -erosion` (<=600L/file, <=120L/func, nesting<=7, max_cognitive_complexity<=60), and repo checks (`AGENTS.md`/`.vernier/policy.yaml`).
3. With `-check`, pass `.scenario_evidence` array from `evaluate -ref HEAD` (`outcome_recorded: true`).
4. For A2/A3 or >150 LOC, follow `recipes/adversarial-self-review.md`; for UI/docs, `references/ui-and-docs-verification.md`.

- Before using third-party libraries/specs, check local RAG via `vrn agent rag search`/`vrn agent rag read`.
- Before reading large code files, use `vrn agent code outline`, `refs`, and `impact`.

## References

| File | Purpose |
|---|---|
| `recipes/discovery.md` Local audit
| `recipes/plan-l2.md` Plan gates, `-check`, `-replace`, `-impact`
| `recipes/evaluate-and-submit.md` | `test-guard`, `arch check`, `spec validate`, `evaluate -ref HEAD [-mutate]`, `submit -evidence -` |
| `recipes/error-recovery.md` | `409`, `tree_sha`, `allowed_paths`, `dirty_after_eval`, `ErrTaintBlocked`, `checks_due`, `mergeBlocked` |
| `recipes/adversarial-self-review.md` | 3-lens diff audit before `submit` (`ADR-0025`) |
| `references/openspec-and-adr.md` | `spec`, `adr`, `adr_mediation`, `arch`, `code`, `doctor -garden`, `spec archive`, `-change`/`-draft`, erosion, DB |
| `references/verification-and-security.md` | `evaluate`, `.scenario_evidence`, `outcome_recorded`, `test-guard`, `audit`, `A0-A4`, `A0-as-Oracle`, `remediation`, `X-VRN-Actor`, zones, taint |
| `references/ui-and-docs-verification.md` UI/docs checks
| `references/git-and-worktrees.md` | Worktrees, `vrn pair`, `wave`, `vrn init --git-hooks`, `make dogfood`, `check-write`, `merge-sync`, `schedule.compatible`, `handoff`/`consult` |
| `references/inbox-and-watch.md` | `inbox`/`ack`/`watch`/`wait`, OOB Git Watcher (`Git · main`, `/api/oob/`), `context --since` |
| `references/coordinator-chief.md` Chief workflow, `ADR-0021`, `ADR-0029`, `control_level`, `A0..A4`, `gate_decision`

Check callers before renames. Evaluate HEAD once per check. Refresh REV right before submit.
