---
status: accepted
affects_c4: [agent, desk, desk-orchestration, desk-transaction, desk-shared, coord, coordinator, spec-catalog, gitcheck, eval, ui-hq, ui-desk, ui-api, macos-shell, model]
capabilities: [agent-inbox, work-review, worktree-git, spec-governance, context-sources]
---

# ADR-0024: Agent DX без иллюзий, устранение Harness Tax и регулятор автономии (LOA 5–7)

> **Уточнение (дополнено ADR-0029, ADR-0025 и ADR-0031):** Опора D (`Autonomy Dial LOA 5–7`: `strict` / `semi_auto` / `green_autopilot`) заменена на единый `Control Level A0–A4` в [ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md); принципы честности формы и нулевого театра безопасности закреплены в [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md). В фактической реализации Опор A–C: команды `vrn agent verify`, `submit --eval-cmd` и функция `includeInErosionTree` не вводились (полиглотный обход эрозии живёт в `internal/openspec/erosion/`); таймаут `vrn agent evaluate` по умолчанию равен `2m` (`internal/eval/evaluator.go:DefaultTimeout`); task-scoped OCC вынесен в `internal/desk/transaction/` и `internal/desk/core/revision/`, а общий PG17 `TestMain` — в `internal/desk/desktest` ([ADR-0031](ADR-0031-desk-package-boundaries.md)).

## В четырёх опорах (объяснение за 60 секунд)

1. **Опора A (W1 · Quick Wins P0 — снятие Harness Tax):** полиглотный обход эрозии (`internal/openspec/erosion/`), передача `-base main` в промпт, защита от `exit-0-без-submit` с `retry cap = 2`, поддержка префиксов `dir/` в `check-write`, сжатие вывода `arch trace`/`erosion`/`reflexion`/`brief`/`context --tier l0` на 95–98% и APFS CoW-клонирование web/node_modules под `.gitignore`.
2. **Опора B (W3 · ACI и хуки):** многосценарный `vrn agent evaluate` (таймаут по умолчанию `2m`, настраивается флагом), task-scoped OCC `-rev` (`internal/desk/transaction/`, `internal/desk/core/revision/`), однострочные отказы хуков без упоминания запрещённого `vrn pair`, а также исправленные `StopGate` и `agy TrajectoryTracker` (отдельные `vrn agent verify` и `submit --eval-cmd` не внедрялись).
3. **Опора C (W2 · Скорость PG17 + Turn-1 Prompt):** общий foreground PG17 `TestMain` + `TEMPLATE DB` (`internal/desk/desktest`, ускорение тестов `internal/desk` в 12–20× и `0` зомби-процессов `postgres`) и Pre-computed Turn-1 Dispatch Prompt с соблюдением анти-эрозийного бюджета строк `600/120`.
4. **Опора D (W4 · Autonomy Dial LOA 5–7):** серверные режимы автономии `strict` / `semi_auto` / `green_autopilot` с **10% Probabilistic Audit Sampling** и **15-секундным окном вето / Undo** при 100% зелёных детерминированных гейтах; переключение режимов доступно только оператору (`ui-hq` / `ui-desk` / `macos-shell`), агентам по-прежнему возвращается `403 Forbidden`.

## Контекст

Форензика **81 реального dispatch-лога** флота воркеров Vernier, три независимых архитектурных аудита Agent DX и анализ рецензируемой литературы 1983–2026 гг. вскрыли системный разрыв между строгостью локального харнеса и реальной производительностью агента и оператора:

1. **Harness Tax и «шумный» ACI (Agent-Computer Interface):**
   - Команды `vrn agent arch trace`, `arch check -erosion`, `arch check -reflexion`, `brief` и `context --tier l0` возвращают десятки килобайт сырого JSON (14–100+ КБ на вызов), выжигая полезный контекст модели без повышения точности (эффект *Harness Tax* / *Squeez* / *TRIM*, 2025–2026; SWE-agent ACI, NeurIPS 2024).
   - Обход дерева эрозии в `internal/openspec/erosion/` исторически охватывал не все языки репозитория, а отсутствие `-base main` в промпте диспатча приводило к ложным сравнениям ветки.
   - `vrn agent check-write` (`internal/desk/transaction/writecheck.go`) отклоняет допустимые префиксы каталогов с завершающим `/` (например, `openspec/changes/archive/agent-dx-and-autonomy-dial/`), вынуждая агента делать лишние повторные вызовы.
   - Воркер может завершиться с кодом выхода `0`, не вызвав `vrn agent submit` (тихая «пустая» остановка), либо уйти в избыточный цикл автоповторов без жёсткого `retry cap = 2`.
   - Работа с фронтендом в изолированных worktree страдает либо от отсутствия web/node_modules, либо от дорогого полного копирования зависимостей вместо мгновенного APFS CoW (`clonefile`) и корректного `.gitignore`.

2. **Трение в циклах проверки, OCC и хуках:**
   - Агент вынужден склеивать 4–5 отдельных команд проверки и ручной `jq`-пайплайн между `evaluate` и `submit`; таймаут `evaluate` слишком тесен для многосценарных прогонов (`internal/eval/`).
   - Глобальный `-rev` (на весь проект) провоцирует ложные `409 Conflict` при параллельной работе нескольких задач во флоте, хотя конфликтующие изменения относятся к другим задачам.
   - Отказы хуков (`internal/hook/`) многословны и местами советуют агенту операторскую команду `vrn pair`, которая запрещена границей полномочий; `StopGate` (`internal/hook/stopgate.go`) и `agy TrajectoryTracker` содержат краевые дефекты подсчёта траектории и условий остановки.

3. **Узкие места скорости тестов PG17 и «холодный» первый ход (Turn-1):**
   - Пакет `internal/desk` поднимает отдельные экземпляры PostgreSQL 17 на каждый тест (`initdb` + `pg_ctl`), что делает локальный прогон медленным и оставляет риск зомби-процессов `postgres` при прерывании.
   - Воркер тратит первые 3–5 ходов на однотипную разведку структуры задачи, разрешённых путей и актуальных команд вместо того, чтобы получать предвычисленный Turn-1 Dispatch Prompt с жёстким бюджетом строк.

4. **Усталость от рутинного подтверждения и парадокс автоматизации (LOA 5–7):**
   - ADR-0012 заложил риск-пропорциональную калибровку доверия L0–L4, но при масштабировании флота ручное подтверждение каждого 100% зелёного `low`-риска приводит к *automation complacency* и слепому rubber-stamping.
   - В то же время переход к бесконтрольному автослиянию разрушает ситуационную осведомлённость оператора (*Ironies of Automation*, Bainbridge 1983; Parasuraman & Manzey 2010; Mitchell, Ghosh & Passi, arXiv:2608.23642). Нужен градуированный серверный регулятор автономии (**Autonomy Dial**, LOA 5–7 по Parasuraman, Sheridan & Wickens 2000) с вероятностным выборочным аудитом и окном вето.

Решение развивает [ADR-0006](ADR-0006-hooks-and-cli-split.md), [ADR-0008](ADR-0008-isolated-eval-pbt-and-retrace.md), [ADR-0010](ADR-0010-context-folding-and-bitemporal-memory.md), [ADR-0012](ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md) и [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md).

## Рассмотренные варианты

| Область | Альтернатива | Решение |
| :--- | :--- | :--- |
| **Сжатие вывода CLI** | Оставить полные JSON-дампы и полагаться на контекстное окно 1M+ токенов | Отклонено: эмпирика *Harness Tax / Squeez / TRIM* и форензика 81 лога показывают деградацию точности и рост стоимости при раздувании вывода инструментов. **Выбрано:** компактный дефолт (сжатие на 95–98%) с опцией `--verbose`/`--full` для отладки. |
| **Изоляция тестов PG17** | Отдельный `initdb` + `pg_ctl` на каждый тест либо SQLite/мок вместо PostgreSQL | Отклонено: `initdb` на тест слишком медленный и плодит зомби; мок/SQLite теряют паритет с реальным PG17 (FTS, `sqlc`, `pg_trgm`). **Выбрано:** единый foreground PG17 в `TestMain` + `CREATE DATABASE ... TEMPLATE ...` (ускорение 12–20×, 0 зомби). |
| **Оптимистическая блокировка (`-rev`)** | Отменить `-rev` полностью | Отклонено: потеря защиты от гонок внутри одной задачи (устаревший план или повторный submit). **Выбрано:** task-scoped OCC `-rev`, изолирующий параллельные задачи друг от друга при сохранении строгого CAS внутри задачи. |
| **Уровень автономии слияний** | Бинарный выбор: только ручной approve (LOA 5) или полный автопилот без участия человека (LOA 8–10) | Отклонено: чистый LOA 5 создаёт усталость при росте флота; бесконтрольный LOA 8–10 вызывает *Ironies of Automation* (Bainbridge 1983) и потерю калибровки (Parasuraman & Manzey 2010). **Выбрано:** серверный Autonomy Dial (`strict` / `semi_auto` / `green_autopilot`, LOA 5–7) + 10% Probabilistic Audit Sampling + 15-сек окно вето / Undo. |
| **Права на Autonomy Dial** | Позволить Шефу-координатору или воркерам повышать режим автономии для «простых» задач | Отклонено: грубое нарушение границы полномочий (ADR-0001, ADR-0006, ADR-0011). **Выбрано:** управление режимом только от оператора через `ui-hq`/`ui-desk`/`macos-shell`; всем агентским токенам — безусловный `403 Forbidden`. |

## Решение

### Опора A (W1 · Quick Wins P0 — устранение Harness Tax)

1. **Полиглотный обход эрозии (`internal/openspec/erosion/`):**
   - Дерево анализа эрозии включает все поддерживаемые `internal/langast` языки репозитория (Go, TypeScript/TSX, JavaScript/JSX, Swift, Java, Kotlin, Python, Rust) при одновременном исключении сгенерированных/внешних артефактов (`node_modules`, `dist`, `.worktrees`, `dbgen`, с учётом `.gitignore` и `.ctxignore`).
2. **Явный `-base main` в промпте диспатча (`internal/coordinator/prompt.go`, `internal/desk/orchestration/coordination/coordinator_supervisor.go`):**
   - Промпт воркера явно фиксирует базовую ветку `-base main` (или целевую ветку задачи) для всех диффов, проверок эрозии и `test-guard`, исключая дрейф сравнения против локального `HEAD`.
3. **Защита от `exit-0-без-submit` и `retry cap = 2` (`internal/desk/orchestration/coordination/coordinator_supervisor.go`, `coordinator_recovery.go`):**
   - Если дочерний процесс воркера завершается с кодом `0`, но в БД отсутствует валидный `submit` для активного `run_id` / `part_key`, супервизор классифицирует запуск как `exited_without_submit` (а не как успешное завершение).
   - Автоматический повтор (retry / resume) ограничен жёстким потолком **`retry cap = 2`** на цикл `(task_id, part_key, plan_version)`; при исчерпании лимита задача переводится в явную эскалацию оператору без бесконечного сжигания токенов.
4. **Поддержка префиксов `dir/` в `check-write` (`internal/desk/transaction/writecheck.go`, `internal/agentcli/check_write.go`):**
   - `vrn agent check-write` корректно нормализует и валидирует пути каталогов с завершающим `/` (например, `openspec/changes/archive/agent-dx-and-autonomy-dial/`), сопоставляя их с разрешёнными префиксами `AllowedPaths` без ложного отказа.
5. **Сжатие вывода CLI на 95–98% (`internal/agentcli/`, `internal/openspec/`):**
   - По умолчанию команды `vrn agent arch trace`, `arch check -erosion`, `arch check -reflexion`, `brief` и `context --tier l0` выдают минимальный структурированный JSON-итог (статус `ok`, счётчики и список нарушений/отклонений, если они есть), сокращая объём вывода на **95–98%** по сравнению с полными графами рёбер и сэмплов.
   - Полные детали (все `convergences`, полные списки файлов и сэмплов) доступны по явному флагу `--verbose` / `--full` для отладки.
6. **`.gitignore` и APFS CoW web/node_modules (`internal/desk/`, `internal/gitcheck/`):**
   - При создании worktree на macOS/APFS выполняется copy-on-write клонирование web/node_modules (через `cp -cR` / `clonefile` при наличии чистого базового web/node_modules), а `.gitignore` гарантирует, что клонированный каталог не загрязняет `git status` и diff-проверки.

### Опора B (W3 · ACI и хуки без парадоксов)

1. **Многосценарный `vrn agent evaluate` (`2m` по умолчанию) (`internal/eval/`, `internal/agentcli/`):**
   - `vrn agent evaluate` поддерживает список сценариев в одном прогоне по `tree_sha` (таймаут по умолчанию `DefaultTimeout = 2m` в `internal/eval/evaluator.go`, с возможностью явного увеличения через флаг). Первоначально обсуждавшиеся обёртки `vrn agent verify` и `vrn agent submit --eval-cmd` в код не добавлялись: агент явно вызывает `vrn agent evaluate` и передаёт `eval-*` доказательства в `vrn agent submit`.
2. **Task-scoped OCC `-rev` (`internal/desk/transaction/`, `internal/desk/core/revision/`):**
   - Оптимистическая блокировка привязана к ревизии конкретной задачи (`task_rev`), а не к глобальному счётчику проекта `desk_rev`. Параллельные коммиты и submit-ы других задач во флоте больше не вызывают ложных `409 Conflict`.
3. **Однострочные отказы хуков без `vrn pair` (`internal/hook/`):**
   - Каждый отказ `PreToolUse` / `StopGate` форматируется в **1 информативную строку** (причина + точное допустимое действие для агента) и **никогда не упоминает** операторскую команду `vrn pair`, недоступную агенту.
4. **Исправленный `StopGate` и `agy TrajectoryTracker` (`internal/hook/stopgate.go`, `internal/hook/lifecycle.go`, `internal/coordinator/parsers.go`):**
   - `StopGate` опирается на фактическое состояние `submit` / `work_run` и не блокирует корректное завершение после валидной сдачи, но перехватывает незавершённый выход с незакоммиченными/несданными правками.
   - `agy TrajectoryTracker` детерминированно отслеживает последовательность вызовов инструментов и шагов `agy`, устраняя расхождения в телеметрии и детекции зацикливания.

### Опора C (W2 · Скорость PG17 + Pre-computed Turn-1 Prompt)

1. **Общий foreground PG17 `TestMain` + `TEMPLATE DB` (`internal/desk/desktest/`, [ADR-0031](ADR-0031-desk-package-boundaries.md)):**
   - Один foreground-процесс PostgreSQL 17 запускается в `TestMain` пакета `internal/desk` (привязан к `ctx`/сигналам тестового бинарника, гарантированное завершение без зомби-процессов).
   - Миграции и базовая схема накатываются **один раз** в шаблонную БД (`vernier_test_template`); каждый тест получает изолированную БД за миллисекунды через `CREATE DATABASE <test_db> TEMPLATE vernier_test_template`.
   - Целевой эффект: ускорение прогона `go test -race ./internal/desk/...` в **12–20×** и **`0` зомби-процессов `postgres`**.
2. **Pre-computed Turn-1 Dispatch Prompt с бюджетом строк `600/120` (`internal/coordinator/prompt.go`, `internal/desk/orchestration/coordination/coordinator_supervisor.go`):**
   - Перед запуском воркера сервер предвычисляет компактный Turn-1 Dispatch Prompt: цель, критерий, `AllowedPaths`, `RequiredChecks`, точные команды проверки, базовую ветку `-base main` и актуальную выжимку затронутых файлов/символов в рамках жёсткого лимита бюджета.
   - Промпт и новый код самого генератора строго соблюдают анти-эрозийный бюджет **`<= 600` строк на файл и `<= 120` строк на функцию**.

### Опора D (W4 · Регулятор автономии — Autonomy Dial LOA 5–7)

Развитие риск-пропорционального кокпита ADR-0012 (L0–L4) до управляемого диапазона **LOA 5–7** (Parasuraman, Sheridan & Wickens 2000):

| Режим (`autonomy_mode`) | LOA | Условия автоматического перехода | Роль оператора (`ui-hq` / `ui-desk` / `macos-shell`) |
| :--- | :---: | :--- | :--- |
| **`strict`** (по умолчанию) | **LOA 5** | Автопринятие отключено; каждый `submit` ждёт явного решения | Подтверждает принятие и слияние вручную |
| **`semi_auto`** | **LOA 6** | `risk == low`, `tainted == false`, 100% зелёные детерминированные гейты (`evaluate`, `test-guard`, `reflexion`, `erosion`, `spec validate`), не затронуты критические пути | **15-секундное окно вето** до слияния + кнопка **Undo**; `medium`/`high` всегда в ручном ревью |
| **`green_autopilot`** | **LOA 6–7** | `risk in {low, medium}`, `tainted == false`, 100% зелёные детерминированные гейты, задача не попала в 10% выборку аудита | **15-секундное окно вето** / **Undo** + уведомление постфактум; `high`-риск, `tainted` и любые красные гейты безусловно эскалируются |

Обязательные инварианты Опоры D:
1. **10% Probabilistic Audit Sampling:** даже при 100% зелёных гейтах в режимах `semi_auto` и `green_autopilot` ровно **10%** подходящих задач принудительно переводятся в обязательное ручное ревью оператора (с пометкой `audit_sample = true`). Это противодействует *automation complacency* и потере ментальной модели кодовой базы (Bainbridge 1983; Parasuraman & Manzey 2010).
2. **15-секундное окно вето и атомарный Undo:** перед финализацией автослияния сервер открывает 15-секундный таймер обратного отсчёта с SSE-событием в `ui-hq` / `ui-desk` и нативным уведомлением в `macos-shell`. Нажатие «Вето» отменяет переход до изменения `main`; после слияния доступен безопасный `Undo` (откат по сохранённому `pre_merge_sha`).
3. **Неприкосновенный периметр `403 Forbidden`:** переключение `autonomy_mode`, изменение параметров выборки аудита, вето и Undo — исключительно операторские эндпоинты (`model` хранит аудит-лог смен режима). Любая попытка агента изменить режим автономии или обойти аудит отклоняется сервером с `403 Forbidden`.

### Поэтапное внедрение (волны W0–W4)

- **W0 (VRN-406, текущий этап):** `ADR-0024`, регистрация в `docs/adr/README.md` (24 ADR) и пакет `openspec/changes/archive/agent-dx-and-autonomy-dial/`. Изменяются только документы ADR и OpenSpec; `openspec/architecture.yaml` не требует новых C4-компонентов или рёбер.
- **W1 (Опора A · Quick Wins P0):** полиглотный обход эрозии (`internal/openspec/erosion/`), `-base main` в промпте, защита от `exit-0-без-submit` + `retry cap = 2`, `check-write` для `dir/`, сжатие вывода CLI на 95–98%, `.gitignore` + APFS CoW web/node_modules.
- **W2 (Опора C · Скорость PG17 + Turn-1 Prompt):** общий foreground PG17 `TestMain` + `TEMPLATE DB` в `internal/desk/desktest` и Pre-computed Turn-1 Dispatch Prompt (`600/120`).
- **W3 (Опора B · ACI и хуки):** многосценарный `evaluate` (`2m` по умолчанию), task-scoped OCC `-rev` (`transaction/` + `core/revision/`), 1-строчные отказы хуков без `vrn pair`, исправленный `StopGate` и `agy TrajectoryTracker`.
- **W4 (Опора D · Autonomy Dial LOA 5–7):** серверные режимы `strict` / `semi_auto` / `green_autopilot`, 10% Probabilistic Audit Sampling, 15-секундное окно вето / Undo, UI-управление в `ui-hq` / `ui-desk` / `macos-shell` и строгий `403` для агентов.

## Последствия

- **Положительные:**
  - Резкое снижение расхода токенов на вызовы харнеса (минус 95–98% шума в CLI-выводах + отсутствие холостых ходов разведки за счёт Turn-1 Prompt).
  - Ускорение обратной связи в `internal/desk` в 12–20× без зомби-процессов PostgreSQL и без ложных `409 Conflict` между параллельными задачами.
  - Управляемый рост пропускной способности флота через Autonomy Dial (LOA 5–7) без потери человеческого контроля, калибровки доверия и безопасности периметра.
- **Компромиссы и риски:**
  - Компактный вывод CLI по умолчанию скрывает полные графы `convergences`; для глубокой диагностики потребуется флаг `--verbose`/`--full`.
  - В `TestMain` + `TEMPLATE DB` важно строго следить за закрытием соединений к шаблонной БД перед `CREATE DATABASE ... TEMPLATE ...`, иначе PostgreSQL отклонит клонирование.
  - 10% Probabilistic Audit Sampling намеренно замедляет 1 из 10 зелёных задач — это осознанная цена за устойчивость к *automation complacency*.

## Проверка

1. **Этап W0 (текущий):** `vrn agent spec validate agent-dx-and-autonomy-dial`, `vrn agent arch check -reflexion -strict`, `vrn agent arch check -erosion`, `vrn agent test-guard -worktree` и проверка регистрации 24 ADR в `docs/adr/README.md`.
2. **Этап W1:** юнит-тесты полиглотного обхода эрозии (`internal/openspec/erosion/`), `check-write` для `dir/`, `exit-0-без-submit` + `retry cap = 2`, замер сжатия байтов вывода CLI (`>= 95%`), тест APFS CoW web/node_modules.
3. **Этап W2:** бенчмарк `go test -race ./internal/desk/...` (ускорение 12–20× и `0` оставшихся процессов `postgres`), тесты Pre-computed Turn-1 Prompt и соблюдения бюджета `600/120`.
4. **Этап W3:** тесты многосценарного `evaluate` (`2m` по умолчанию), конкурентных submit-ов разных задач под task-scoped `-rev`, 1-строчных отказов хуков (отсутствие `vrn pair`), `StopGate` и `agy TrajectoryTracker`.
5. **Этап W4:** тесты конечного автомата `strict`/`semi_auto`/`green_autopilot`, статистическая проверка 10% Probabilistic Audit Sampling, таймера 15-сек вето / Undo, эскалации `high`/`tainted` и запрета `403 Forbidden` для агентских токенов.

## Исследовательские основания

- **Yang, J., Jimenez, C. E., Wettig, A., Lieret, K., Yao, S., Narasimhan, K., & Press, O. (2024).** *SWE-agent: Agent-Computer Interfaces Enable Automated Software Engineering.* Advances in Neural Information Processing Systems (NeurIPS 2024). (Проектирование лаконичного, отказоустойчивого ACI с компактной обратной связью и минимальным числом ошибочных ходов.)
- **Harness Tax / Squeez / TRIM (2025–2026).** Серия эмпирических работ по стоимости обвязки и сжатию выводов инструментов кодирующих агентов (*Harness Tax*, *Squeez*, *TRIM*). (Обоснование сжатия диагностического вывода CLI на 95–98%, однострочных отказов хуков и предвычисленного Turn-1 промпта.)
- **Bainbridge, L. (1983).** *Ironies of Automation.* Automatica, 19(6), 775–779. (Фундаментальное обоснование риска деградации навыков и потери ситуационной осведомлённости оператора при чрезмерной автоматизации; мотивация 10% Probabilistic Audit Sampling.)
- **Parasuraman, R., Sheridan, T. B., & Wickens, C. D. (2000).** *A Model for Types and Levels of Human Interaction with Automation.* IEEE Transactions on Systems, Man, and Cybernetics — Part A: Systems and Humans, 30(3), 286–297. (10-уровневая шкала автономии LOA; формальное обоснование рабочего диапазона LOA 5–7 для `strict` / `semi_auto` / `green_autopilot` и 15-секундного окна вето.)
- **Parasuraman, R., & Manzey, D. H. (2010).** *Complacency and Bias in Human Use of Automation: An Attentional Integration.* Human Factors, 52(3), 381–410. (Механизмы *automation complacency* и *automation bias* при высокой базовой надёжности систем; обоснование выборочного аудита и жёсткой эскалации при аномалиях.)
- **Mitchell, M., Ghosh, S., & Passi, S. (2026).** [arXiv:2608.23642](https://arxiv.org/abs/2608.23642). (Калибровка уровней автономии и риск-пропорционального надзора человека над агентными системами без иллюзий полной автономности.)
