# Рецепт: Evaluate и Submit

Пошаговая предсдаточная проверка и подача `submit -evidence`.

## 1. Подготовка коммита

- Убедись, что `git status --short` пуст и собран один чистый коммит от базы ветки (`<base>`).
- Проверь, что `git diff --name-only <base>..HEAD` содержит только пути из `-path` части.

## 2. Статические стражи

Выполни перед `evaluate` одной цепочкой:

```sh
vrn agent test-guard -worktree \
  && vrn agent arch check -reflexion -strict \
  && vrn agent arch check -erosion -base <base>
```

Если `main` ушёл вперёд с несвязанными тестами, передавай `-base <base> -head HEAD` в `test-guard`.

## 3. Изолированный `evaluate` по каждому `-check`

Запускай из привязанного worktree на `HEAD` с **точным** текстом сценария из плана (`show VRN-N` -> `required_checks`):

```sh
vrn agent evaluate -ref HEAD \
  -scenario "<EXACT_CHECK_1>" \
  -cmd "<test cmd 1>" > /tmp/ev1.json
```

Проверь в каждом файле: `"passed": true`, `"dirty_after_eval": false`, `"outcome_recorded": true` (автоматический `POST /api/check-outcome` с `tree_sha`) и наличие `"scenario_evidence"`.

## 4. Безопасная сборка массива `-evidence`

Не используй `echo "$EV"` в `zsh` — встроенный `echo` портит escape-последовательности в JSON. Собирай массив из временных файлов через `python3` или `jq`:

```sh
EV_JSON=$(python3 -c 'import json,sys; print(json.dumps([json.load(open(p))["scenario_evidence"] for p in sys.argv[1:]], ensure_ascii=False))' /tmp/ev1.json /tmp/ev2.json)
# альтернатива с jq:
# EV_JSON=$(jq -cs '[.[].scenario_evidence]' /tmp/ev1.json /tmp/ev2.json)
```

## 5. Подача `submit`

Получи свежий `rev` (`vrn agent show VRN-N`) и отправь доказательства через `printf '%s'` в stdin (нельзя совмещать `-body -` и `-evidence -`):

```sh
SHA=$(git rev-parse HEAD)
printf '%s' "$EV_JSON" | vrn agent submit VRN-N \
  -rev "$REV" -part R1 -run "$RUN" -sha "$SHA" \
  -evidence - -body "Краткая сводка изменений и проверок"
rm -f /tmp/ev1.json /tmp/ev2.json
```

При `409` (`снимок устарел`) перечитай `rev` и повтори `submit` один раз.
