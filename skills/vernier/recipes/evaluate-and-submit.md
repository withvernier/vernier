# Рецепт: Evaluate и Submit

Предсдаточная проверка и подача `submit -evidence -` (гейт `A2`; `A3` операторский при `a0–a2`, делегируется Координатору при `control_level = a3 | a4` и 100% зелёных `A0`, смена `control_level` — `403` для агентов; `A4` слияние).

## 1. Старт, обновление базы, коммит и стражи

- **Всегда** вызывай `vrn agent start` **до** коммитов и `cherry-pick` на ветке (иначе `start` отклонит непринятые коммиты).
- Если в `main` по ходу запуска пришёл prerequisite-фикс, **не** делай сырой `git rebase main` под текущим запуском (`submit` проверяет `CheckDiff(run.BaseSha, HEAD)`): сделай `vrn agent stop` -> `git reset --hard main` -> `vrn agent start` -> перенеси коммит/stash.
- `git status --short` чист; `git diff --name-only <base>..HEAD` внутри `-path`.
- Запусти стражи одной цепочкой (при правках `docs/adr/` или `openspec/` добавь `vrn agent spec validate` для `adr_mediation` и пустых `warnings`):

```sh
vrn agent test-guard -worktree \
  && vrn agent arch check -reflexion -strict \
  && vrn agent arch check -erosion -base <base>
```

Если `main` ушёл вперёд, передавай `-base <base> -head HEAD` в `test-guard`.

## 2. Изолированный `evaluate`

Запускай на `HEAD` с **точным** текстом сценария из `show VRN-N` (`required_checks`):

```sh
vrn agent evaluate -ref HEAD \
  -scenario "<EXACT_CHECK_1>" \
  -cmd "<test cmd 1>" > /tmp/ev1.json
```

Проверь: `"passed": true`, `"dirty_after_eval": false`, `"outcome_recorded": true` и `"scenario_evidence"`.

## 3. Сборка `-evidence` и `submit`

Точные флаги `submit`: `-rev`, `-part`, `-run`, `-sha`, `-holder`, `-body`, `-evidence -` (НЕ `-proof` и НЕ `-summary`). Не используй `echo "$EV"` в `zsh` -- собирай JSON через `python3`/`jq` и передавай через `printf '%s'` (нельзя совмещать `-body -` и `-evidence -`):

```sh
EV_JSON=$(python3 -c 'import json,sys; print(json.dumps([json.load(open(p))["scenario_evidence"] for p in sys.argv[1:]], ensure_ascii=False))' /tmp/ev1.json /tmp/ev2.json)
SHA=$(git rev-parse HEAD)
printf '%s' "$EV_JSON" | vrn agent submit VRN-N \
  -rev "$REV" -part R1 -run "$RUN" -sha "$SHA" -holder "$HOLDER" \
  -evidence - -body "Краткая сводка изменений и проверок"
rm -f /tmp/ev1.json /tmp/ev2.json
```

При `409` (`снимок устарел`) перечитай `rev` (`show VRN-N`) и повтори `submit` один раз.
