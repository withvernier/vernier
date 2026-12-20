# Задачи реализации

- [x] R1. Реализовать чанкер, клиент эмбеддингов (Ollama + OpenAI-compatible) и RRF-ранжирование в `internal/viking/`.
- [x] R1. Добавить производные таблицы `search_chunks` и `search_chunk_embeddings` в `internal/desk/migrations.go`, инициализацию эмбеддера в `internal/desk/db.go` и гибридное хранилище/поиск PG 17 в `internal/desk/hybrid_search.go` с полными интеграционными тестами.
- [x] R1. Добавить флаги `-listen` и `-public-host` в `cmd/vrn-desk/main.go` с тестами и упаковать `vrn-desk` + опциональный `ollama` в `Dockerfile`, `.dockerignore`, `docker-compose.yml` и `docs/docker.md`.
- [x] R2. Подключить `searchHybridLocal` к `/api/search`, `context --search` и MCP `sdd_search_context` в `internal/desk/search.go` и `internal/desk/mcp_context.go` с тестами сквозного поиска.
