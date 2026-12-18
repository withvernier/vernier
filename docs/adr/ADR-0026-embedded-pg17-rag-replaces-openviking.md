---
status: proposed
affects_c4: [desk, rag, viking, agent]
capabilities: [context-sources]
---

# ADR-0026: Встроенный гибридный RAG в PostgreSQL 17 заменяет внешний OpenViking и CTX Hub

## В трёх предложениях

Встроенный гибридный RAG на PostgreSQL 17 (`internal/rag` + `vrn agent rag` + локальный индекс `desk`) полностью закрывает задачи поиска по спецификациям, ADR и документам проекта с криптографической привязкой к коммитам Git и без внешних демонов. Внешний OpenViking (`github.com/volcengine/OpenViking/sdk/go`) и профиль CTX Hub (`ctx search`) убираются из контура Vernier в два этапа. Этап 1 удаляет внешний SDK, сетевые клиенты и внешние пути поиска; Этап 2 переносит оставшиеся локальные утилиты из `internal/viking` в `internal/rag` и удаляет пакет `internal/viking`.

## Контекст

На раннем этапе Vernier использовал внешний демон OpenViking (через `github.com/volcengine/OpenViking/sdk/go`) и CLI-профиль CTX Hub (`ctx search`) для семантического поиска по документам, с `circuit breaker` (`gobreaker/v2`), экспоненциальными ретраями (`backoff/v5`) и резервным локальным Okapi BM25 fallback.

С внедрением встроенного локального гибридного RAG на PostgreSQL 17 (`internal/rag`, `vrn agent rag`, `internal/desk/hybrid_search.go`) ситуация принципиально изменилась:

1. **Автономность и отсутствие внешних демонов (ADR-0019, ADR-0020).** Vernier работает из коробки с управляемым или системным PostgreSQL 17 без отдельного внешнего сервиса индексации и без конфигурации `VRN_OV_URL` / `VRN_OV_HUB_REPO`.
2. **Качество поиска и гибридное ранжирование.** Встроенный RAG объединяет морфологический полнотекстовый поиск PostgreSQL 17 (`tsvector` для русского и английского языков), триграммный поиск (`pg_trgm`), опциональные локальные/совместимые эмбеддинги (Ollama / OpenAI-compatible) с инкрементальным кэшем по `content_sha256`, Reciprocal Rank Fusion (RRF) и опциональный cross-encoder reranker. При отсутствии БД в read-only тестах и автономных сценариях работает локальный Okapi BM25.
3. **Строгая локальная приватность и проверяемость происхождения.** Все индексы строятся как пересобираемая производная проекция исключительно по подтверждённым (`confirmed`) файлам целевой ветки Git; письма зоны `private` не попадают в индекс, а каждое совпадение проверяется по `commit SHA` и `SHA-256` байтов файла. Внешний OpenViking и CTX Hub не могли гарантировать совпадение версии файла с локальной веткой Git и требовали отдельного контура оффлайн-грантов (`VRN_OV_FALLBACK_MANIFEST`), circuit breaker и изоляции отказов доступа.
4. **Экономия материи и сокращение цепочки поставок (ADR-0025).** Поддержка мёртвого внешнего SDK (`volcengine/OpenViking/sdk/go`), сетевых клиентов `hub.go`/`browse.go`/`circuit_breaker.go` и веток `VRN_OV_*` в `desk` и `agentcli` создаёт лишнюю сложность, риск уязвимостей в зависимостях и ложное ожидание внешней инфраструктуры.

## Рассмотренные варианты

| Вариант | Оценка | Решение |
|---|---|---|
| **Оставить OpenViking и CTX Hub как опциональные провайдеры рядом с PG17 RAG** | Отклонено: дублирует два контура поиска, удерживает внешний SDK в `go.mod`, требует отдельной политики оффлайн-грантов и ломает принцип «без лишней материи» (ADR-0025). | Отклонено |
| **Удалить весь пакет `internal/viking` за один шаг** | Отклонено: локальные типы (`Hit`, `SearchResult`, `Document`, `Chunk`, `BM25Index`, `Embedder`, `ValidateQuery`, `ValidateResourceURI`, `TrustLevel`) используются в `internal/desk`, `experiments/project-retrieval` и локальном гибридном поиске; разовое переименование раздуло бы дифф и смешало удаление внешней зависимости с рефакторингом пакетов. | Отклонено |
| **Двухэтапное удаление с явным переходом на встроенный PG17 RAG** | Выбрано: Этап 1 немедленно убирает внешний SDK, сетевые клиенты и внешние пути поиска при минимальном риске; Этап 2 чисто унифицирует локальные примитивы в `internal/rag`. | Выбрано |

## Решение

Зафиксировать встроенный гибридный RAG на PostgreSQL 17 (`internal/rag` + `vrn agent rag` + локальный индекс `desk`) как единственный поддерживаемый контур поиска по знаниям Vernier и выполнить удаление OpenViking / CTX Hub в два этапа:

### Этап 1 (текущее изменение)

1. Удалить зависимость `github.com/volcengine/OpenViking/sdk/go` из `go.mod` и `go.sum` (при этом `github.com/sony/gobreaker/v2` сохраняется для fail-fast circuit breaker в `internal/coordinator/watchdog.go`, а `github.com/cenkalti/backoff/v5` сохраняется для `internal/jira/client.go`).
2. Удалить внешние сетевые и CLI-клиенты из `internal/viking`: `hub.go`, `circuit_breaker.go`, `browse.go` и их тесты, а также очистить `internal/viking/viking.go` от всех сетевых вызовов OpenViking SDK, оставив только локальные типы, константы, `ValidateQuery` и `ValidateResourceURI`.
3. Удалить `App.ov` и внешний путь `searchExternal` / `searchGrant` из `internal/desk/{db,search,search_access,search_origin}.go`, переведя `/api/search`, `/api/find` и MCP `sdd_search_context` на строго локальный PG17 гибридный RAG (`searchHybridLocal`) с резервным локальным Okapi BM25 (`localBM25Index`).
4. Удалить сетевые вызовы OpenViking SDK из `internal/agentcli/{catalog,main}.go`, оставив локальное чтение и навигацию `viking://resources/git/local-.../` по файлам текущего Git-репозитория (`localVikingResource`), и убрать импорт `OpenViking/sdk/go` из `experiments/project-retrieval/viking.go`.
5. Обновить `openspec/architecture.yaml` (удалить внешний узел `index` и связи `viking -> index`, `viking -> hub`, обновить трассу компонента `viking`) и `openspec/specs/context-sources/spec.md`.

### Этап 2 (последующая задача)

1. Перенести оставшиеся локальные модули (`bm25.go`, `chunker.go`, `embedder.go`, `hybrid.go`, `provenance.go`, `ValidateQuery`, `ValidateResourceURI`, `Hit`, `SearchResult`) из `internal/viking` в `internal/rag`.
2. Обновить импорты в `internal/desk` и `experiments/project-retrieval`, перевести трассу и компонент C4 в `openspec/architecture.yaml` полностью на `rag`, после чего удалить пакет `internal/viking`.

## Последствия

- **Плюсы:**
  - Из `go.mod` исчезает внешняя зависимость `github.com/volcengine/OpenViking/sdk/go`.
  - Поиск в Desk, CLI и MCP больше никогда не совершает скрытых сетевых вызовов во внешний OpenViking или подпроцесс `ctx search` и не требует переменных `VRN_OV_URL` / `VRN_OV_HUB_REPO` / `VRN_OV_FALLBACK_MANIFEST`.
  - Все результаты поиска привязаны к локальным файлам и коммитам Git с проверкой SHA-256.
  - Код `internal/desk/search*.go`, `internal/agentcli/{catalog,main}.go` и `internal/viking` становится заметно проще и легче для сопровождения.
- **Ограничения и миграция:**
  - Команда `vrn agent spec relations` и чтение удалённых URI `viking://resources/...`, не относящихся к текущему локальному репозиторию, больше не поддерживаются и возвращают явную ошибку.
  - Историческая команда `vrn-compare` (`ctx-compare -> hub` в `openspec/architecture.yaml`) не затрагивается этим решением и выводится отдельно.

## Проверка

- `go build ./...` и `go test -run=^$ ./...` подтверждают отсутствие импортов `github.com/volcengine/OpenViking/sdk/go` во всём репозитории.
- `go test -race ./internal/viking/... ./internal/agentcli/...` и `go test -race ./internal/desk -run 'TestSearch|TestHybrid|TestRAG|TestMCP'` проверяют локальный гибридный поиск PG17, локальный BM25 fallback, MCP-инструменты и локальную навигацию `viking://`.
- `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion -base main` подтверждают согласованность C4-манифеста и соблюдение потолков размера файлов и функций.
