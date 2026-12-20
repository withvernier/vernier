# Design: Agent DX без иллюзий, устранение Harness Tax и регулятор автономии (LOA 5–7)

## 1. Архитектура четырёх опор и актуальные границы C4

```mermaid
flowchart LR
  subgraph W1["Опора A (W1): Quick Wins P0 — снятие Harness Tax"]
    ER["spec-catalog\nПолиглотный includeInErosionTree"] --> CMP["agent CLI\nСжатие trace/erosion/reflexion/brief/l0 (-95..98%)"]
    CW["desk + agent\ncheck-write для dir/"] --> SUP["coordinator + desk\n-base main, exit-0-без-submit, retry cap 2"]
    COW["gitcheck + desk\n.gitignore + APFS CoW web/node_modules"] --> SUP
  end

  subgraph W2["Опора C (W2): Скорость PG17 + Turn-1 Prompt"]
    PG["desk TestMain\nForeground PG17 + TEMPLATE DB (12-20x, 0 зомби)"]
    T1["coordinator prompt.go\nPre-computed Turn-1 Prompt (600/120)"]
  end

  subgraph W3["Опора B (W3): ACI и хуки"]
    VER["agent CLI\nvrn agent verify"] --> EV["eval + agent\nМногосценарный evaluate (5m) + submit --eval-cmd"]
    OCC["desk + model\nTask-scoped OCC -rev"] --> EV
    HK["agent / internal/hook\n1-строчные отказы без vrn pair + StopGate + agy TrajectoryTracker"]
  end

  subgraph W4["Опора D (W4): Autonomy Dial (LOA 5-7)"]
    DIAL["desk + model\nstrict / semi_auto / green_autopilot"] --> AUDIT["10% Probabilistic Audit Sampling"]
    DIAL --> VETO["15s Veto Window / Undo\n(100% зелёные гейты)"]
    UI["ui-hq / ui-desk / ui-api / macos-shell\nТолько оператор (агентам 403)"] --> DIAL
  end
```

### Границы C4
- Используются исключительно актуальные компоненты из `openspec/architecture.yaml`: `agent`, `desk`, `coordinator`, `spec-catalog`, `gitcheck`, `eval`, `ui-hq`, `ui-desk`, `ui-api`, `macos-shell`, `model` (устаревший `mail-ui` не используется).
- Все четыре опоры укладываются в существующие связи C4 без добавления новых компонентов или рёбер.

## 2. Опора A (W1 · Quick Wins P0)

1. **Полиглотный `includeInErosionTree` (`internal/openspec/erosion.go`):** опирается на `internal/langast` и фильтрует все поддерживаемые языки репозитория (Go, TS/TSX, JS/JSX, Swift, Java, Kotlin, Python, Rust), соблюдая `.gitignore` и `.ctxignore`.
2. **Явный `-base main` в промпте:** `internal/coordinator/prompt.go` и `internal/desk/coordinator_supervisor.go` всегда включают целевую базовую ветку (`-base main`) в инструкции диффа и проверок.
3. **Защита от `exit-0-без-submit` и `retry cap = 2`:** завершение воркера с `exit code 0` без зафиксированного `submit` в БД для активного `run_id` не считается успехом и помечается как `exited_without_submit`; число автоматических ретраев жёстко ограничено `<= 2`, после чего требуется решение оператора.
4. **Поддержка `dir/` в `check-write`:** `internal/desk/writecheck.go` и `internal/agentcli/check_write.go` нормализуют пути каталогов с завершающим `/` и сверяют их с префиксами `AllowedPaths` без ложного отказа.
5. **Сжатие вывода CLI на 95–98%:** `arch trace`, `arch check -erosion`, `arch check -reflexion`, `brief` и `context --tier l0` по умолчанию возвращают компактную сводку (статус, счётчики, только ошибки/расхождения); подробный граф выдаётся по флагу `--verbose`/`--full`.
6. **`.gitignore` и APFS CoW `web/node_modules`:** создание worktree на macOS/APFS клонирует `web/node_modules` через copy-on-write (`clonefile`/`cp -cR`), а `.gitignore` гарантирует чистый `git status`.

## 3. Опора C (W2 · Скорость PG17 + Turn-1 Prompt)

1. **Общий foreground PG17 `TestMain` + `TEMPLATE DB`:** в `internal/desk` один foreground-экземпляр PostgreSQL 17 запускается в `TestMain`, один раз инициализирует шаблонную БД с миграциями, а каждый тест создаёт изолированную БД через `CREATE DATABASE <name> TEMPLATE <template>`. После завершения `TestMain` процесс PostgreSQL детерминированно останавливается (`0` зомби), а время прогона сокращается в **12–20×**.
2. **Pre-computed Turn-1 Dispatch Prompt (`600/120`):** сервер заранее собирает компактный контекст первого хода (цель, критерии, разрешённые пути, команды проверки, `-base main` и выжимку целевых файлов), сокращая разведочные ходы до минимума при строгом соблюдении анти-эрозийного бюджета `<= 600` строк/файл и `<= 120` строк/функция.

## 4. Опора B (W3 · ACI и хуки)

1. **`vrn agent verify`:** единая команда прогона обязательных проверок (тесты с `-race`, `arch check -reflexion -strict`, `arch check -erosion`, `test-guard -worktree`, `spec validate`) с компактным JSON-резюме.
2. **Многосценарный `evaluate` (`5m`) + `submit --eval-cmd`:** `internal/eval` принимает несколько сценариев в одном прогоне с таймаутом `5m`, а `vrn agent submit --eval-cmd` атомарно запускает оценку и прикладывает `scenario_evidence` без ручного `jq`.
3. **Task-scoped OCC `-rev`:** оптимистическая блокировка сверяется по ревизии задачи (`task_rev`), устраняя ложные `409 Conflict` между независимыми параллельными задачами.
4. **1-строчные отказы хуков, `StopGate` и `agy TrajectoryTracker`:** отказы `internal/hook` укладываются в 1 строку и не содержат ссылок на запрещённый для агентов `vrn pair`; `StopGate` и `agy TrajectoryTracker` точно отслеживают траекторию вызовов и состояние сдачи.

## 5. Опора D (W4 · Autonomy Dial LOA 5–7)

1. **Серверные режимы:** `strict` (LOA 5, ручное подтверждение), `semi_auto` (LOA 6, автопринятие `low`-риска при 100% зелёных гейтах) и `green_autopilot` (LOA 6–7, автопринятие `low`/`medium` при 100% зелёных гейтах; `high`-риск, `tainted` и красные гейты всегда эскалируются).
2. **10% Probabilistic Audit Sampling:** 10% подходящих «зелёных» задач принудительно направляются на обязательное ручное ревью оператора (`audit_sample = true`) для профилактики *automation complacency*.
3. **15-секундное окно вето и Undo:** перед финализацией слияния открывается 15-секундный обратный отсчёт в `ui-hq` / `ui-desk` / `macos-shell` с кнопкой вето и последующим безопасным Undo по `pre_merge_sha`.
4. **Граница полномочий (`403 Forbidden`):** только оператор может менять `autonomy_mode`, параметры аудита, применять вето и Undo; агентским токенам возвращается `403 Forbidden`.
