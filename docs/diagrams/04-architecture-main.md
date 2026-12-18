# Безопасность, слияние, события и контракты

[Открыть схемы 16-19](atlas.html#s15) | [Архитектура C4](../architecture/c4.md) | [Команды агента](../agent.md)

Четыре схемы описывают подсистемы актуального `main`, обеспечивающие защиту записи, бесконтактное слияние и `merge-sync`, живую доставку событий и версионность OpenSpec.

## 1. Контур безопасности и хуков

Внешний harness (`agy` или `codex`) вызывает `vrn-agent hook` на пяти точках жизненного цикла (`session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`). Защита объединяет проверку границ запуска, разбор shell-команд, поиск секретов, IFC-метки и AST-контроль ослабления тестов.

```mermaid
flowchart TD
    A["Операция агента (shell / запись файла)"] --> P["PreToolUse: vrn-agent hook"]
    P --> S["Shell-токенизатор и read-only классификатор"]
    S --> W["check-write: запуск, часть, пути, L3"]
    W --> G["gitleaks/v8 и IFC taint tracking"]
    G --> Q{"Политики пройдены?"}
    Q -->|Нет| X["Остановить и показать правило"]
    Q -->|Да| E["Выполнить и записать co-edit tracker"]
    E --> ST["Stop-gate перед завершением хода"]
    ST --> AST["gotreesitter AST-guard (Go/TS/JS/Python)"]
    AST -->|Ослабление тестов| L3["Блокировка до явного L3 waiver"]
    AST -->|Чисто| OK["Разрешить submit и записать outcome"]
```

Правила работают локально без обхода `vrn-desk`: при попытке скрытого удаления проверок или `t.Skip` срабатывает `test-guard`, а продолжение допускается только после явного решения L3.

## 2. Конвейер слияния и merge-sync

После приёмки результатов (L2) разработчик выполняет слияние (L4). `gitcheck` под блокировкой `gofrs/flock` различает чистый fast-forward, бесконтактный 3-way `git merge-tree`, обновление открытой целевой ветки (`updateCheckout`) и ветку после `vrn-agent merge-sync` с проверкой тождественности дерева (`sameReviewedTree`).

```mermaid
flowchart TD
    R["Принятый SHA (L2)"] --> PRE["Проверка истории и конфликтов"]
    PRE --> M{"Состояние целевой ветки?"}
    M -->|Линейная история| FF["Fast-forward (обновление ссылки или main)"]
    M -->|Разошлась без конфликтов| TW["Бесконтактный 3-way (git merge-tree)"]
    M -->|Есть конфликты| RS["Почта: request_sync агенту"]
    RS --> MS["vrn-agent merge-sync в worktree"]
    MS --> ST{"sameReviewedTree подтверждён?"}
    ST -->|Да| FF
    ST -->|Нет / изменился код| CP2["Повторная приёмка (новый CP2)"]
    FF --> GP["observeGit -> git_proof (L0)"]
    TW --> GP
    GP --> KN["Закрытие задачи + предложение обновить знания"]
```

Даже при открытой в проекте ветке `main` с локальными неотслеживаемыми файлами Git защищает локальные правки (`--no-autostash --no-overwrite-ignore`) и не затирает их.

## 3. Живые события, API и устойчивый поиск

`vrn-desk` обслуживает Sliding Desk (`web/`), CLI (`vrn` / `vrn agent`) и MCP-клиенты из одного процесса: JSON API построен на Huma v2 + Chi (OpenAPI 3.1, Orval и RFC 9457 `problem+json`), миграции PostgreSQL 17 ведёт `goose/v3` (включая встроенный гибридный поиск `tsvector` + `pg_trgm` + RRF и таблицы `Claims`), а уведомления идут мгновенно через SSE `/api/events`.

```mermaid
flowchart LR
    UI["Sliding Desk (web/, OKLCH)"] -->|HTTP + SSE /api/events| API["vrn-desk: Huma v2 + Chi"]
    CLI["Kong CLI vrn / vrn agent"] -->|HTTP + watch SSE| API
    MCP["MCP-клиенты"] -->|Streamable HTTP /mcp| API
    API -->|goose/v3 + pgx + RRF| PG[("PostgreSQL 17")]
    API --> VK["internal/viking"]
    VK -->|sony/gobreaker/v2 + backoff/v5| OV["OpenViking / CTX Hub"]
    VK -.->|fallback при деградации| BM["Локальный BM25"]
```

Если OpenViking недоступен или сработал circuit breaker, закреплённые версии OpenSpec/ADR и локальный BM25-поиск продолжают работать без потери решений.

## 4. Жизненный цикл контракта OpenSpec + C4 + ADR

Изменение поведения оформляется в изолированном черновике `-draft`, замораживается по SHA-256 при утверждении плана (CP1), проверяется побайтно в коммите при сдаче (`submit`) и после подтверждённого слияния попадает в автоматическое предложение на обновление базовых знаний.

```mermaid
sequenceDiagram
    participant A as Агент
    participant S as spec-catalog
    participant D as Vernier Desk и Почта
    actor U as Разработчик
    A->>S: Подготовить -draft (proposal, delta, design, tasks)
    S-->>A: spec validate + сверка C4/ADR
    A->>D: plan -change SLUG -draft DIR
    D->>U: Письмо CP1 (вкладки OpenSpec, ADR, C4, plan-diff)
    U->>D: Утвердить план (SHA-256 снимок заморожен)
    A->>D: submit -run ID -sha SHA -evidence
    D->>S: CheckPinnedFiles (сверка байтов коммита в Git)
    S-->>D: Совпадает со снимком плана
    D->>U: Письмо CP2 -> приёмка -> слияние L4
    D->>U: После git_proof: предложение «Обновить знания»
```

Статусы ADR и базовые спецификации никогда не переписываются автоматически при слиянии — их обновление выносится в отдельное согласованное изменение.
