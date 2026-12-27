# Рецепт: Evaluate и Submit

Проверка и `submit -evidence -` (`A2`; `A3` — Координатор при `control_level=a3|a4` и зелёных `A0`; смена уровня — `403`; `A4` — слияние). Вызывай `vrn agent` (или абс. путь).

## 1. Старт, scope, база и стражи

- `vrn agent start` **до** коммитов/`cherry-pick`; проверь scope разом: `vrn agent check-write VRN-N -run "$RUN" -part R1 -all`.
- Без `git rebase main` под активным запуском (`CheckDiff(run.BaseSha, HEAD)`): `stop` -> `git reset --hard main` -> `start` -> перенос коммита.
- Чистый `git status --short`; дифф в `-path`; `task_attention` закрыты (`attention list`/`resolve`), иначе `Stop-gate` заблокирует завершение.
- Стражи цепочкой (при правке `docs/adr/`/`openspec/` добавь `spec validate`; Stop-gate проверит `.vrn/checks.json` с `when_changed`):

```sh
vrn agent test-guard -worktree \
  && vrn agent arch check -reflexion -strict \
  && vrn agent arch check -erosion -base <base>
```

Если `main` ушёл вперёд — `test-guard -base <base> -head HEAD`. Не ослабляй assertions под исходными именами тестов.

## 2. Изолированный `evaluate` (в памяти)

Не пиши файлы вне worktree (`PreToolUse` запрещает). Бери точные `required_checks` из `show VRN-N -compact`. Для мутаций (`ADR-0036`): `-mutate [-mutate-base REF] [-mutate-max 16] [-mutate-min-score 0]`.

- **1 сценарий** (`.scenario_evidence` и `.evidence`):
```sh
EV_JSON=$(vrn agent evaluate -ref HEAD \
  -scenario "<CHECK_1>" -cmd "<cmd 1>" | jq -c '[.scenario_evidence]')
```
- **Несколько `-scenario` одной командой** (бери `.evidence`; `.scenario_evidence` отсутствует):
```sh
EV_JSON=$(vrn agent evaluate -ref HEAD \
  -scenario "<C1>" -scenario "<C2>" -cmd "<cmd>" | jq -c '.evidence')
```
- **Разные команды** — объедини в памяти: `jq -nc --argjson a "$EV1" --argjson b "$EV2" '$a + $b'`.

Проверь `"passed": true`, `"dirty_after_eval": false`, `"outcome_recorded": true`.

## 3. Сборка `-evidence` и `submit`

Подавай JSON через `printf '%s'` (`echo` в `zsh` портит JSON). Свежий `REV` бери перед `submit`. В remote-режиме есть `-no-push`; доп. файлы — `artifact attach`.

```sh
SHA=$(git rev-parse HEAD)
REV=$(vrn agent next VRN-N | jq -er '.rev') &&
  printf '%s' "$EV_JSON" | vrn agent submit VRN-N \
  -rev "$REV" -part R1 -run "$RUN" -sha "$SHA" -holder "$HOLDER" \
  -evidence - -body "Итог изменений и проверок"
```

При `409` обнови `REV` и повтори 1 раз при неизменных `run` и scope.
