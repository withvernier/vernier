# Дизайн встроенного локального гибридного поиска и Docker-упаковки

## Границы компонентов C4

- `viking` (`internal/viking/chunker.go`, `embedder.go`, `hybrid.go`):
  - Чистый чанкер Markdown/YAML документов по заголовкам `##`, `###`, `####` с вычислением `content_sha256`, якоря раздела и уровня приоритета документа (`active_spec`, `adr`, `doc`, `change`, `archive`).
  - HTTP-клиент эмбеддингов с поддержкой Ollama (`/api/embed`) и OpenAI-compatible (`/v1/embeddings`), настраиваемый через `VRN_EMBED_URL`, `VRN_EMBED_MODEL`, `VRN_EMBED_KEY`, `VRN_EMBED_PROVIDER`, `VRN_EMBED_ALLOW_INSECURE_HTTP`.
  - Детерминированное кодирование векторов `float32` в `[]byte` (little-endian), точное косинусное сходство и гибридное ранжирование Reciprocal Rank Fusion (`FuseRRF`) с понижающим множителем для архивных документов.
- `desk` + `model` (`internal/desk/migrations.go`, `db.go`, `hybrid_search.go`, далее `search.go` и `mcp_context.go` в `R2`):
  - Идемпотентные производные таблицы `search_chunks` и `search_chunk_embeddings` в схеме `ctx_next` (без изменения `goose_db_version = [1, 2]`).
  - Ограничение `CHECK (trust_zone = 'confirmed')`: личная почта и черновики (`private`) физически не допускаются в индекс.
  - Поиск в PostgreSQL 17: `to_tsvector('russian', ...)` + `to_tsvector('english', ...)` + опциональное расширение `pg_trgm` (`similarity`) в схеме `ctx_next` с мягкой деградацией на чистый `tsvector`, если расширение недоступно.
  - Инкрементальная синхронизация по `(repo_key, commit_sha)`: пересчёт эмбеддингов выполняется только для пар `(content_sha256, model_id)`, отсутствующих в `search_chunk_embeddings`.
- Docker (`cmd/vrn-desk/main.go`, `Dockerfile`, `.dockerignore`, `docker-compose.yml`, `docs/docker.md`):
  - Флаги `-listen` (по умолчанию `127.0.0.1`) и `-public-host` (по умолчанию `127.0.0.1:<port>`): внутри контейнера процесс слушает `0.0.0.0:8791`, а `securityMiddleware` по-прежнему принимает только `Host: 127.0.0.1:8791` и `Origin: http://127.0.0.1:8791`.
  - Многоступенчатый `Dockerfile` (Go builder + Debian с PostgreSQL 17 и `git`, непривилегированный пользователь `vrn`) и `docker-compose.yml` с публикацией порта строго на `127.0.0.1:8791:8791` и опциональным сервисом `ollama` (профиль `semantic`).
