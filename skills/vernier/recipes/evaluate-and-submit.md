# Рецепт: Evaluate и Submit

Предсдаточная проверка и подача `submit -evidence -` (`A2`; `A3` делегируется при `control_level = a3|a4` и зелёных `A0`, смена `control_level` — `403` для агентов; `A4` слияние).

## 1. Старт, база, коммит и стражи

- **Всегда** вызывай `vrn agent start` **до** коммитов и `cherry-pick` (иначе `start` отклонит непринятые коммиты).
- При новом prerequisite в `main` **не** делай сырой `git rebase main` под активным запуском (`submit` проверяет `CheckDiff(run.BaseSha, HEAD)`): `stop` -> `git reset --hard main` -> `start` -> перенос коммита/stash.
- `git status --short` чист; `git diff --name-only <base>..HEAD` внутри `-path`.
- Chain the guards. For `docs/adr/` or `openspec/` edits, add `vrn agent spec validate`; check `adr_mediation` and empty `warnings`.

```sh
vrn agent test-guard -worktree \
  && vrn agent arch check -reflexion -strict \
  && vrn agent arch check -erosion -base <base>
```

If `main` advanced, use `test-guard -base <base> -head HEAD`. The guard counts assertions by test name. Keep the original assertions under that name when splitting tests.

## 2. Изолированный `evaluate`

Run heavy checks only through `evaluate -ref HEAD`, once per required scenario after committing. Use the exact `required_checks` scenario from `show VRN-N`. For diff-scoped mutation (`ADR-0036`, fail-closed), add `-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]`.

```sh
vrn agent evaluate -ref HEAD \
  -scenario "<EXACT_CHECK_1>" \
  -cmd "<test cmd 1>" > /tmp/ev1.json
```

Проверь: `"passed": true`, `"dirty_after_eval": false`, `"outcome_recorded": true` и `"scenario_evidence"`.

## 3. Сборка `-evidence` и `submit`

Collect `scenario_evidence` from each report. Pipe the array with `printf '%s'` (`echo` in `zsh` can alter JSON). Pass the summary via `-body` because `-evidence -` uses stdin. Fetch the fresh Desk `REV` immediately before submit.

```sh
EV_JSON=$(jq -sc 'map(.scenario_evidence)' /tmp/ev1.json)
SHA=$(git rev-parse HEAD)
REV=$(vrn agent show VRN-N | jq -er '.rev') &&
  printf '%s' "$EV_JSON" | vrn agent submit VRN-N \
  -rev "$REV" -part R1 -run "$RUN" -sha "$SHA" -holder "$HOLDER" \
  -evidence - -body "Summary of changes and checks"
rm -f /tmp/ev1.json
```

On stale revision (`409`), refresh `REV` and retry once if the run and scope still match.
