# Рецепт: План A2 (Scope & Ready)

Читай перед `vrn agent plan` / `proposal`. Гейты `A0-A4`: `A2` план/приёмка; `A3` операторский при `a0-a2` (Координатор при `control_level=a3|a4` и 100% `A0`; смена уровня -- `403`). `L0/L1/L2` -- только `--tier`.

## Границы части (`-row`) и гранулярность `R1..Rk`

- Одна связная цель на часть (код + тесты, без смешения PR). Одного `R1` достаточно для локальной правки в 1 слое/риске (`<= 8` prod-файлов).
- Обязательно дроби на `R1..Rk`, если `> 8` prod-файлов или затронуты разные слои/риски: разделяй security/SQL, структурный рефакторинг, API/UI и i18n/docs.
- Параллельные части -- с непересекающимися `-path`; зависимые -- через `-depends R1` (и `-input VRN-M:R1`).

## Пути (`-path`) и Plan Preflight Guard

- Только реальные пути в `HEAD` (`vrn agent code map|impact`, `git ls-files`), иначе `ghost_path_typo`. Каталоги оканчиваются на `/` (`src/api/`); glob (`*`, `**`) запрещены.
- **Параллелизм**: задавай точные пути вместо широких каталогов (`src/`, `locales/`), чтобы задачи шли параллельно.
- **Гранулярность (`oversized_plan_part` / `mixed_part_concerns`)**: при warning переразбей `-row` на `R1..Rk` (`<= 8` prod-файлов, 1 слой/риск на часть), вынося security/SQL, рефакторинг и i18n/docs в отдельные части.
- **Связность (`plan_preflight_deps`)**: дели backend + OpenAPI (`R1`) и клиент + UI (`R2`; схему брать через `git show <r1-branch>:<schema>` и откатывать до коммита).
- **Эрозия (`520`/`600`/`120`)**: при `erosion_headroom_low` (`>= 520` строк) добавь sibling-файл в `-path` (пределы `600` строк/файл, `120`/функцию).
- Новый пакет/C4: добавь `openspec/architecture.yaml` (`missing_c4_manifest`) и ADR (`missing_adr_for_new_c4`/`adr_mediation_ratchet`). Включай тесты, новые файлы и `openspec/changes/<slug>/`.

## Проверки (`-check`) и обновление (`-replace` / `-impact`)

- `-check` кратко (`<= 160` симв., лимит `200`), проверяй: `vrn agent evaluate -ref HEAD -scenario "<EXACT_CHECK>" -cmd "<cmd>"`.
- `-replace` -- только в `plan_review`. Правка утверждённого плана: все `-row` в прежнем порядке + `-impact R<N>`, без `-replace`.
