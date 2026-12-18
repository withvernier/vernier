---
task: VRN-255
adrs: [ADR-0004, ADR-0010]
---
# Встроенный локальный гибридный поиск и упаковка в Docker

## Why

После перехода на автономную работу в Vernier без старого Hub локальный поиск без внешнего OpenViking ограничен базовым BM25 по целым файлам: без русской морфологии, без разбиения на разделы и сценарии, без приоритета актуальных спецификаций над архивными изменениями и без семантических эмбеддингов для перефразировок. Кроме того, для воспроизводимого развёртывания локального `vrn-desk` с PostgreSQL 17 и опциональным локальным эмбеддером Ollama отсутствует Docker-упаковка.

## What Changes

- Добавить в `internal/viking` чанкер документов (`##`, `### Requirement:`, `#### Scenario:`) с классификацией актуальности (`active` vs `archive`), клиент эмбеддингов для Ollama (`/api/embed`) и OpenAI-compatible (`/v1/embeddings`), сериализацию векторов, косинусное сходство и объединение рангов Reciprocal Rank Fusion (RRF).
- Добавить в `internal/desk` пересобираемую производную проекцию в PostgreSQL 17 (`search_chunks`, `search_chunk_embeddings`) с `tsvector` (`russian` + `english`), опциональным `pg_trgm`, инкрементальным кэшем эмбеддингов по `(content_sha256, model_id)` и строгой изоляцией зоны `private`.
- Подключить встроенный гибридный поиск к `/api/search`, `context --search` и MCP `sdd_search_context` с честным режимом (`hybrid` / `lexical`) и сохранением внешнего OpenViking (`VRN_OV_URL`) как опционального командного слоя.
- Упаковать `vrn-desk` (Go + PostgreSQL 17 + `git`, non-root) и опциональный сервис `ollama` в `Dockerfile`, `.dockerignore` и `docker-compose.yml` с безопасным разделением `-listen` и `-public-host` (`127.0.0.1:<port>`).

## Impact

- C4-компоненты: `viking`, `desk`, `model` (PostgreSQL 17), `cmd/vrn-desk`.
- Возможность OpenSpec: `context-sources`.
- Зависимости: без SQLite, без обязательного `pgvector`, без новых сторонних Go-модулей.
