# Рецепт: План A2 (Scope & Ready)

Читай перед `vrn agent plan` / `proposal`. Гейты `A0-A4`: `A2` план/приёмка; `A3` операторский при `a0-a2` (Координатор при `control_level=a3|a4` и 100% `A0`; смена уровня -- `403`). `L0/L1/L2` -- только `--tier`.

## Границы части (`-row`) и гранулярность `R1..Rk`

- Одна связная цель на часть (код + тесты, без смешения PR). Одного `R1` достаточно для локальной правки в 1 слое/риске (`<= 8` prod-файлов).
- Split `R1..Rk` for `> 8` prod files, distinct layers/risks, or `oversized_plan_part` / `mixed_part_concerns`.
- Параллельные части -- с непересекающимися `-path`; зависимые -- через `-depends R1` (и `-input VRN-M:R1`).

## Пути (`-path`) и Plan Preflight Guard

- Только реальные пути в `HEAD` (`vrn agent code map|impact`, `git ls-files`), иначе `ghost_path_typo`. Каталоги оканчиваются на `/` (`src/api/`); glob (`*`, `**`) запрещены.
- **Параллелизм**: задавай точные пути вместо широких каталогов (`src/`, `locales/`), чтобы задачи шли параллельно.
- Before planning a symbol deletion or rename, run `vrn agent code refs <symbol>` and check callers. Include affected callers in `-path` or migrate them in a prerequisite part.
- **Связность (`plan_preflight_deps`)**: дели backend + OpenAPI (`R1`) и клиент + UI (`R2`; схему брать через `git show <r1-branch>:<schema>` и откатывать до коммита).
- **Эрозия (`520`/`600`/`120`)**: при `erosion_headroom_low` (`>= 520` строк) добавь sibling-файл в `-path` (пределы `600` строк/файл, `120`/функцию).
- Новый пакет/C4: добавь `openspec/architecture.yaml` (`missing_c4_manifest`) и ADR (`missing_adr_for_new_c4`/`adr_mediation_ratchet`). Включай тесты, новые файлы и `openspec/changes/<slug>/`.

## Проверки (`-check`) и обновление (`-replace` / `-impact`)

- Use targeted `-check` commands that finish in under 60s and cover changed behavior. Assign each scenario to one parallel task. Keep text `<= 160` chars (limit `200`). Verify with `vrn agent evaluate -ref HEAD -scenario "<EXACT_CHECK>" -cmd "<cmd>"`.
- `-replace` -- только в `plan_review`. Правка утверждённого плана: все `-row` в прежнем порядке + `-impact R<N>`, без `-replace`.
