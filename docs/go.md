# Go в Vernier

В корневом модуле (`go.mod`, Go 1.26) четыре команды в `cmd/` и модульные пакеты в `internal/`, плюс встроенный каталог скилла в `skills/` и генератор статического портала документации в `scripts/pagesgen/` (build tag `pagesgen`).

Для работы с проектом запустите из его корня `go run ./cmd/vrn-desk -project -repo .` или `vrn desk start`. По умолчанию клиент проверяет ветку `main` (для другой ветки укажите `-branch`). В отдельном терминале можно поднять учебный экземпляр через `go run ./cmd/vrn-desk -port 8792`.

| Экземпляр | Почта | Редактор | Данные |
| :--- | :--- | :--- | :--- |
| Проект | [8791](http://127.0.0.1:8791/) | [Открыть](http://127.0.0.1:8791/?editor) | `~/.vernier` |
| Учебный | [8792](http://127.0.0.1:8792/) | [Открыть](http://127.0.0.1:8792/?editor) | `~/.vernier-demo` |

Рабочий каталог данных привязан к пути репозитория и целевой ветке. Для второго проекта выберите свой каталог через `-data`.

## Модульная раскладка пакетов

Команды находятся в `cmd/`, реализация — в `internal/` по рекомендациям [Go server project layout](https://go.dev/doc/modules/layout#server-project). Полная карта файлов — в [`docs/dev/codebase.md`](dev/codebase.md).

| Пакет | За что отвечает |
| :--- | :--- |
| [`cmd/vrn`](../cmd/vrn) | Единый CLI (Kong): операторские команды верхнего уровня (`setup`, `init`, `doctor`, `status`, `open`, `desk`, `backup`, `worktree`, `close`), `vrn agent` и скрытый `vrn hook`. |
| [`cmd/vrn-agent`](../cmd/vrn-agent) | Переходный алиас непривилегированного JSON-клиента агента и интеграционные тесты рабочего цикла. |
| [`cmd/vrn-desk`](../cmd/vrn-desk) | Локальный HTTP/SSE/MCP сервер на `127.0.0.1`, управление PostgreSQL 17 и `vrn-desk backup`. |
| [`cmd/vrn-compare`](../cmd/vrn-compare) | Read-only сравнение снимков классического CTX (`go run ./cmd/vrn-compare examples/changed.json`). |
| [`internal/desk`](../internal/desk) | Модульный сервер Почты ([ADR-0031](adr/ADR-0031-desk-package-boundaries.md)): встроенный UI (`internal/desk/ui`), `RouteRegistry` и deny-by-default ACL (`routes/`), субъекты (`auth/`), структурированные ошибки (`deskkit/`), транзакции (`transaction/`), оркестрация (`orchestration/{mail,search,intake,integration,coordination,branches,delivery,reports,runners}`), `coord/`, `merge/`, `knowledge/`, `integrations/` (MCP/PR), `events/` (SSE), `pgops/` и 38 миграций `goose/v3`. |
| [`internal/agentcli`](../internal/agentcli) | Дерево команд `vrn agent` и модульные подпакеты (`deskapi/`, `deskclient/`, `deskcmd/`, `contextpack/`, `contextdelta/`, `codecheck/`, `delivery/`, `hooks/`, `ops/`, `workflow/`, `freshness/`). |
| [`internal/hook`](../internal/hook) | 5-событийные хуки (`agy`/`codex`), парсер shell (`shell_*.go`), политики безопасности (`policy_*.go`), `CoEditTracker`, `TrajectoryTracker`, `StopGate`, сканирование секретов и 2D IFC `taint`. |
| [`internal/security`](../internal/security) | Общий детектор секретов `gitleaks/v8` без утечки сырых значений и аудит Unicode BiDi/Tags/zero-width + prompt-injection. |
| [`internal/gitcheck`](../internal/gitcheck) | Проверки рабочей копии, области записи, diff между деревьями коммитов, fast-forward и 3-way `git merge-tree`, операции worktree и AST-защита тестов (`testguard*.go` для Go, TS/JS и Python). |
| [`internal/openspec`](../internal/openspec) | Загрузка и валидация `openspec/architecture.yaml`, спецификаций, ADR, drift/diff, `remediation` и контроль эрозии (`erosion.go`). |
| [`internal/eval`](../internal/eval) | Изолированный read-only Evaluator во временном detached worktree по `tree_sha` (`dirty_after_eval == false`, `evidence_sha256`). |
| [`internal/coordinator`](../internal/coordinator) | Движок Chief Coordinator, Event Coalescer, карантинный intake и рантайм CLI-воркеров с контролем `control_level` (`a0\|a1\|a2\|a3\|a4`, [ADR-0029](adr/ADR-0029-control-level-and-a0-a4-gates.md)). |
| [`internal/rag`](../internal/rag) | Встроенный локальный гибридный RAG в PostgreSQL 17 (`tsvector` + `pg_trgm` + опциональные эмбеддинги + RRF + реранкер) и локальный Okapi BM25 fallback ([ADR-0026](adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)). |
| [`internal/research`](../internal/research) | Канал научного знания arXiv / OpenAlex с SSRF-защитой, двухпроходной IFC-санитизацией и Citation Grounding Gate. |
| [`internal/schedule`](../internal/schedule) и [`internal/langast`](../internal/langast) | Планировщик совместимых частей (MWIS) и многоязычный AST-анализатор (`gotreesitter`). |
| [`internal/i18n`](../internal/i18n) | Каталоги локализации на 9 языков для CLI и UI ([ADR-0028](adr/ADR-0028-i18n-and-multilingual-docs.md)). |
| [`internal/jira`](../internal/jira) | Опциональная публикация одного согласованного комментария в Jira при приёмке результата. |
| [`internal/ctx`](../internal/ctx) и [`internal/acceptance`](../internal/acceptance) | Чтение снимков классического CTX и чистая модель вычисления независимой приёмки без БД и сети. |
| [`scripts/pagesgen`](../scripts/pagesgen) | Генератор документации (HTML и VitePress) с перезаписью ссылок и экранированием Vue-тегов. |

## Что происходит при нажатии «Утвердить»

1. Обработчик `POST /api/action` ([`internal/desk/orchestration/mail/api.go`](../internal/desk/orchestration/mail/api.go)) проверяет `Host`/`Origin`/`X-VRN-Desk`, запрет для `X-VRN-Actor: agent`, идемпотентность `command_id` (`desk_commands`) и передаёт команду в `App.change` ([`internal/desk/http.go`](../internal/desk/http.go)) с таймаутом 12 секунд ([отмена операций через контекст](https://go.dev/doc/database/cancel-operations)).
2. `pgx.BeginFunc` открывает транзакцию, блокирует `SELECT rev FROM desk_meta FOR UPDATE` и сверяет ревизию снимка.
3. `work.apply` ([`internal/desk/transaction/work_apply.go`](../internal/desk/transaction/work_apply.go)) проверяет актуальность запроса, записывает решение и инкрементирует `desk_meta.rev` в той же транзакции ([Executing transactions](https://go.dev/doc/database/execute-transactions)).
4. После коммита публикуется компактное SSE-событие в `/api/events`, а при конфликте версий возвращается RFC 9457 `409 Conflict` (внутренние ошибки возвращают `500` без текста SQL).

## Дисциплина эрозии и проверки

Продуктовый Go-код подчиняется автоматическому контролю эрозии (`vrn agent arch check -erosion`, [`internal/openspec/erosion.go`](../internal/openspec/erosion.go)):

- **Максимум 600 строк на файл** (`max_file_lines <= 600`);
- **Максимум 120 строк на функцию** (`max_func_lines <= 120`);
- **Не более 15% дублирования кода** (`max_clone_ratio <= 0.15` по скользящему окну в 6 нормализованных строк).

```sh
go vet ./...
go test -race ./...
go vet -tags pagesgen ./scripts/...
go test -race -tags pagesgen ./scripts/...
vrn agent arch check
vrn agent arch check -erosion
```

Для проверки сохранения решений в PostgreSQL убедитесь, что в `PATH` доступен `pg_config` (PostgreSQL 17) и тест `TestDeskPostgres` возвращает `PASS` (без `-short`). Подробный рабочий процесс описан в [`docs/dev/development.md`](dev/development.md).
