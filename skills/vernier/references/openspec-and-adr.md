# OpenSpec, ADR и архитектурный контроль

## Базовая навигация и проверки

Из корня репозитория начинай анализ с read-only команд каталога:

- `spec list`, `spec show NAME` и навигация по `vernier://` URI (`spec abstract|overview|read|ls|tree|browse VERNIER_URI`) — список возможностей OpenSpec, активных изменений и локальное чтение ресурсов.
- `spec validate [CHANGE]` — проверить синтаксис, YAML frontmatter, дельты, ссылки, отчёт `adr_mediation` (`components_governed`, `components_proposed_only`, `components_unmediated`, `pairs_*`, `specs_*`) и пути в backticks принятых ADR (`adr.missing-path` должны быть пустыми). Без аргумента проверяет весь каталог, с именем `CHANGE` — конкретное изменение.
- `spec archive SLUG [--dry-run] [--dir DIR]` — проверить готовность изменения (перенесены ли требования в `openspec/specs/` без пробелов `KnowledgeGaps` и нет ли коллизии в `openspec/changes/archive/`) и перенести каталог `openspec/changes/<slug>/` в `openspec/changes/archive/<slug>/` (с `--dry-run` — безопасная проверка без перемещения; при неперенесённых требованиях возвращает `remediation.next_cmd`).
- `adr list` и `adr show ADR-NNNN` — список и полный текст архитектурных решений.
- `arch trace [CAPABILITY|COMPONENT|ADR-NNNN|FILE]` — проследить связь между возможностями, компонентами C4, ADR, файлами и тестами.
- `arch bootstrap [-dir DIR] [--write] [--force]` — генерация/проверка каркаса OpenSpec и C4-манифеста.
- `code (map [DIR] [-budget 8192] [-tests] | outline PATH | refs SYMBOL [DIR] [-limit 200] | http [-snapshot FILE] [-base REF] | impact PATH_OR_SYMBOL...) [-dir ROOT]` — полиглотная AST-навигация (карта репозитория, структура файла, ссылки на символ, инвентарь HTTP-маршрутов, анализ влияния `write_candidates`/`active_task_collisions`/`collision_free_paths`/`contract_dependencies` перед планом).
- `arch check [-reflexion [-strict]] [-erosion] [-base REF] [-report-only] [-include-baseline] [-full] [-max-func-lines N] [-max-file-lines N] [-max-nesting N] [-max-cognitive-complexity N] [-max-clone-ratio F] [-dir DIR]` — проверка C4-границ, многосигнальный Reflexion Check (`go_import`, `go_embed`, `http`, `sse`, `via:`; в `/api/knowledge` выполняется через `CheckReflexionFS` на закоммиченном Git-дереве `fs.FS`), ratchet ADR-опосредования (`adr_mediation_ratchet` в `-reflexion -strict` блокирует новые неопосредованные C4-компоненты) и (с `-erosion`) структурной эрозии кода (включая неблокирующий двухконтурный `anti_fragmentation`).
- `doctor` / `doctor -garden` — read-only аудит среды и свежести документации: включает проверку `config` (`ADR-0065`: валидация `runtime.yaml` и аудит неизвестных/deprecated `VRN_*` с подсказкой `vrn config validate --strict`), `adr_mediation`, незаархивированные изменения в `openspec/changes/` (с исполняемой командой `vrn agent spec archive <slug>` в `archive_candidate`), ADR в статусе `proposed` и пакеты `internal/*`, не привязанные к `openspec/architecture.yaml`. (Также доступен `doctor -brownfield` для оценки готовности проекта к OpenSpec.)
- `rag (sources | search [-source KEY] [-authority 1..4] [-limit 8] <QUERY> | read [-toc] [-section TITLE] [-max-bytes 12000] <rag://URI>)` — read-only поиск и чтение подключённых библиотек/документации во встроенном PG17 RAG (монтирование/переиндексация `vrn rag mount|unmount|reindex|status|model pull` — строго операторские команды).

## Подготовка изменения (`-change` и `-draft`)

Для изменения поведения подготовь пакет в `openspec/changes/<slug>/`:

1. `proposal.md` — обязательно с YAML frontmatter:
   ```yaml
   ---
   task: VRN-N
   adrs: [ADR-0006]
   ---
   ```
   и разделами `## Why`, `## What Changes`, `## Impact` (укажи затронутые компоненты C4).
2. `design.md` — архитектурный дизайн, границы компонентов и инварианты.
3. `tasks.md` — чеклист шагов реализации и проверки.
4. Дельты `specs/<capability>/spec.md` — разделы `## ADDED Requirements` / `## MODIFIED Requirements` / `## REMOVED Requirements`.

**Черновик до разрешения записи (`-draft`)**:
- Пока запись в рабочую копию не одобрена планом, готовь черновик во внешнем каталоге `DIR` за пределами рабочей копии со **всей структурой OpenSpec**: скопируй туда `openspec/config.yaml`, `openspec/architecture.yaml`, `openspec/specs/`, `docs/adr/` и само изменение `openspec/changes/<slug>/`, чтобы `spec validate` и сверка дайджестов закреплённых файлов проходили без ошибок.
- Передавай в план `plan VRN-N -rev N ... -change SLUG -draft DIR`.
- Если материалы уже находятся в рабочей копии проекта, опускай `-draft`: `plan VRN-N -rev N ... -change SLUG`.
- Включай пути самого изменения (`openspec/changes/<slug>/`) и затрагиваемых ADR/C4 в `-path` плана.
- Проверяй закреплённый снимок через `review ID` (поле `openspec`). Для проектов без OpenSpec используй обычный `-spec FILE.md`.

## Трассировка C4 и бюджет эрозии кода

- **Сохранение трассировки C4 при рефакторинге**: перед переносом функций и типов запускай `arch trace`; оставляй трассируемые символы (`traces:` в `openspec/architecture.yaml`) в их трассируемых файлах, если обновление `openspec/architecture.yaml` не включено в `-path` текущей задачи.
- **Целевые лимиты эрозии (`vrn agent arch check -erosion`, задаются в `.vernier/policy.yaml` и могут только ужесточать встроенные пороги):**
  - продакшен файл кода: `<= 600` строк (`max_file_lines`);
  - функция: `<= 120` строк (`max_func_lines`);
  - глубина вложенности: `max_nesting <= 7` (фактический ориентир `<= 6`);
  - когнитивная сложность функции: `max_cognitive_complexity <= 60`;
  - доля клонов кода: `<= 15%` (`max_clone_ratio`);
  - **правило sibling-файла (`erosion_headroom_low`):** если изменяемый файл уже `>= 520` строк (запас `<= 80L`), сразу закладывай новый sibling-файл в том же каталоге в `-path` плана и выноси новую логику туда; неблокирующий контур `anti_fragmentation` следит за чрезмерным дроблением.
- **Встроенный гибридный RAG (`internal/rag`, `ADR-0026`)**: индексация и семантический поиск знаний работают на встроенном PostgreSQL 17 (`internal/rag` + FTS/векторный поиск), полностью заменив устаревшие внешние демоны знаний; чтение внешних библиотек доступно агенту через `vrn agent rag sources|search|read`.
- **Гигиена окружения и слоистая конфигурация (`ADR-0065`, `arch.env-hygiene`):**
  - Три слоя: `internal/runtimeconfig` (`defaults < runtime.yaml < env < CLI flags`), доменное состояние в PG17 и межпроцессный IPC-контракт `internal/processenv`.
  - В доменных пакетах `internal/**` запрещены новые ad-hoc вызовы `os.Getenv`/`os.LookupEnv`/`os.Setenv` (allowlist граничных пакетов: `cmd/**`, `internal/runtimeconfig/`, `internal/processenv/`, `internal/agentcli/`, `internal/hook/`). Конфигурация передаётся через DI (`runtimeconfig` или листовые опции для `internal/eval` и `internal/coordinator`), IPC — через `internal/processenv`. AST-страж `internal/openspec/env_hygiene.go` (`CompareEnvHygieneFS`) работает в режиме ratchet; операторская диагностика — `vrn config show|validate [--strict]` и `GET /api/config/effective` (`403` для агента).
- **SQL-контракт `sqlc` и планирование (репозиторий Vernier)**: весь SQL в `internal/desk/**` ведётся строго через `sqlc` (`internal/desk/sql/{migrations,queries}/*.sql` -> `sqlc.yaml` -> `make sqlc` -> `internal/desk/dbgen/`). При добавлении или изменении SQL в `internal/desk/**` план обязан включать `internal/desk/sql/queries/*.sql`, `sqlc.yaml` и `internal/desk/dbgen/` с последовательной передачей владения (зависимые части `R1..Rk` через `-depends`, без параллельного владения `sqlc.yaml` и `internal/desk/dbgen/`). **Никогда не добавляй сырой inline SQL в `internal/desk/**/*.go`**: его блокируют `vrn agent arch check -reflexion -strict` и AST-тест `TestNoInlineSQLInDeskGoFiles` (`internal/desk/orchestration/coordination/sql_hygiene_test.go`). После правок в `internal/desk/sql/queries/*.sql` запускай `make sqlc`, `vrn agent arch check -reflexion -strict` и `go test ./internal/desk/orchestration/coordination -run TestNoInlineSQLInDeskGoFiles`.

## Дисциплина требований и сценариев

- Каждое требование формулируй нормативно через `SHALL` или `MUST` и при необходимости маркируй стабильными идентификаторами `REQ-*` / `SCN-*`.
- К каждому требованию добавляй проверяемые сценарии `#### Scenario:` в формате `- **WHEN** ...` / `- **THEN** ...`, включая **граничные и негативные случаи** (отказы, конфликты, некорректный ввод).
- Подтверждай выводы реальным прогоном тестов: присутствие имени теста в спецификации или трассировке не доказывает его прохождение.
- **Противоречие OpenSpec, теста и задачи (`ADR-0033`, A0-as-Oracle)**: детерминированный слой A0 остаётся конечным арбитром. Если требование OpenSpec, существующий тест и постановка задачи несовместимы, запрещено подгонять или ослаблять тест ради «зелёного» прогона — немедленно вызови `vrn agent ask VRN-N -rev N -reason spec_test_conflict ...` с вариантами разрешения (и при системном конфликте зафиксируй его через `vrn agent friction VRN-N -category spec_test_conflict -summary "..."`).

## После одобрения плана, слияния и консолидации (Gardener)

- Перед записью вызови `check-write`; перед сдачей сверь закоммиченные `proposal.md`, дельты, ADR и C4 с утверждённым снимком в `review ID`.
- Любое изменение утверждённого контракта требует нового плана A2.
- Не меняй статус ADR (`proposed` -> `accepted`) автоматически без согласования. При повышении статуса ADR обязательно проверь и обнови тесты генерации статического сайта (`scripts/gen_pages_test.go` / `make test-pages`), чтобы фикстуры статусов оставались синхронизированными.
- **Цикл консолидации `merge → promote → vrn agent spec archive`**:
  1. После A4-слияния задачи с `-change SLUG` фоновая проверка `refreshKnowledge` сверяет `openspec/specs/` и проверяет наличие `openspec/changes/<slug>/` в `HEAD`: если требования ещё не перенесены, письмо обновления знаний перечисляет пробелы (`KnowledgeGaps`) и напоминает после переноса выполнить `vrn agent spec archive <slug>`; если требования уже перенесены, но каталог ещё не в `openspec/changes/archive/`, письмо формирует секцию «Готово к архивации» с командами `vrn agent spec archive <slug> --dry-run` и `vrn agent spec archive <slug>`.
  2. Обновление базовых спецификаций `openspec/specs/` (`promote`) и перенос каталога в `openspec/changes/archive/` планируй согласованным изменением после слияния в целевую ветку: сначала проверь готовность через `vrn agent spec archive <slug> --dry-run`, затем выполни `vrn agent spec archive <slug>` и прогони `vrn agent spec validate`.
  3. Для периодической санитарной проверки («gardener») запускай `vrn agent doctor -garden` и закрывай `archive_candidate` через `vrn agent spec archive <slug>`.
