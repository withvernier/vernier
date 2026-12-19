# Рецепт: План A2 (Scope & Ready Standard)

Читай перед `vrn agent plan` / `proposal`. Гейты: `A0–A4` (`A2` план/приёмка, `A3` всегда человек); `L0–L2` — только `--tier`.

## Границы части (`-row`)

- Одна связная цель на часть (правки и их тесты вместе, без смешения независимых PR).
- Зависимые части: `-depends R1` (и `-input VRN-M:R1`). Не дублируй пути между параллельными частями.

## Пути (`-path`) и Plan Preflight Guard

- Только реальные пути в `HEAD` (`vrn agent code map|impact` или `git ls-files`), иначе `ghost_path_typo`.
- Каталоги оканчиваются на `/` (`src/api/`); файлы — точным путём; glob (`*`, `**`) запрещены.
- **Эрозия (`520` / `600` / `120`)**: если файл кода `>= 520` строк (`erosion_headroom_low`), включи sibling-файл, чтобы не превысить `600` строк/файл и `120` строк/функция.
- Новый пакет/компонент C4: проверь `openspec/architecture.yaml` (`missing_c4_manifest`) и ADR-опосредование (`missing_adr_for_new_c4` / `adr_mediation_ratchet`), включив их в `-path`.
- Включай затрагиваемые тесты, новые файлы и `openspec/changes/<slug>/`.

## Проверки (`-check`) и обновление (`-replace` / `-impact`)

- Формулируй `-check` кратко (`<= 160` символов; предел `200`) и проверяй через `vrn agent evaluate -ref HEAD -scenario "<EXACT_CHECK>" -cmd "<cmd>"`.
- `-replace` — **только** для замены неутверждённого плана в `plan_review`.
- Правка утверждённого плана: отправь **все** `-row` в прежнем порядке и `-impact R<N>` для затронутых частей, **без** `-replace`.
