# Рецепт: План A2 (Scope & Ready)

Читай перед `vrn agent plan` / `proposal`. Гейты `A0-A4`: `A2` план/приёмка; `A3` операторский при `a0-a2` (Координатор при `control_level=a3|a4` и 100% `A0`; смена — `403`). `L0/L1/L2` — только `--tier`.

## 1. Предложение и части `R1..Rk`

- `vrn agent proposal -rev N -title "..." -body "..." [-row ... -path ... -check ...]` (с `-row/-path/-check` добавляет черновик `vrn-plan`; без `VRN-N` в теле).
- Одна цель на часть (код + тесты); `R1` достаточно для локальной правки в 1 слое (`<= 8` prod-файлов).
- Дели `R1..Rk` при `> 8` prod-файлах, разных слоях/рисках или `oversized_plan_part`/`mixed_part_concerns`.
- Параллельные части — с непересекающимися `-path` (кроме `additive_manifests`, `ADR-0066`); зависимые — `-depends R1`, `-input VRN-M:R1`.

## 2. Пути (`-path`) и Preflight Guard

- Только реальные пути в `HEAD` (`vrn agent code map|impact`, `git ls-files`), иначе `ghost_path_typo`. Каталоги на `/`; glob запрещены. После `start` подтверди scope разом: `vrn agent check-write VRN-N -run ID -part R1 -all`.
- **Параллелизм**: точные пути вместо широких каталогов (`src/`, `locales/`).
- Перед удалением/переименованием символа выполни `vrn agent code refs <symbol>` (маршруты — `code http`) и включи вызывающий код в `-path` или в предварительную часть.
- **Связность (`plan_preflight_deps`)**: дели backend+OpenAPI (`R1`) и клиент+UI (`R2`; схему бери через `git show <r1-branch>:<schema>`, откатывай до коммита).
- **Эрозия (`520`/`600`/`120`)**: если файл `>= 520` строк (`erosion_headroom_low`), сразу добавь sibling-файл в `-path` (потолки: `600` строк/файл, `120`/функцию).
- Новый пакет/C4: `openspec/architecture.yaml` (`arch bootstrap`), ADR (`missing_adr_for_new_c4`/`adr_mediation_ratchet`), тесты, новые файлы и `openspec/changes/<slug>/`.

## 3. Проверки (`-check`) и обновление плана

- Адресные `-check` (`< 60s`, `<= 160` симв., лимит `200`), 1 сценарий — 1 задаче. Проверка: `evaluate -ref HEAD -scenario "<C1>" [-scenario "<C2>"] -cmd "<cmd>"` (1 -> `[.scenario_evidence]`/`.evidence`, несколько -> `.evidence`).
- `-replace` — только в `plan_review`. Правка утверждённого плана: все `-row` в прежнем порядке + `-impact R<N>`, без `-replace`.
