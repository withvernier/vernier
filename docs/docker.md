# Запуск Vernier в Docker

`Dockerfile` и `docker-compose.yml` упаковывают `vrn-desk` (с встроенным PostgreSQL 17, `pg_trgm` и `git`) от непривилегированного пользователя `postgres` и опциональный локальный сервис `ollama` для семантических эмбеддингов.

## 1. Базовый запуск (встроенный лексический поиск PostgreSQL 17)

```sh
docker compose up -d --build
```

Интерфейс и API будут доступны строго на loopback хоста: `http://127.0.0.1:8791`.

## 2. Полный гибридный режим с локальным Ollama (`bge-m3`)

```sh
VRN_NEXT_EMBED_URL=http://ollama:11434 \
VRN_NEXT_EMBED_MODEL=bge-m3 \
VRN_NEXT_EMBED_ALLOW_INSECURE_HTTP=1 \
docker compose --profile semantic up -d --build
```

При первом запуске `ollama-pull` скачает модель `bge-m3` в том `ollama_models`. Векторы чанков кэшируются в PostgreSQL (`search_chunk_embeddings`) по `(content_sha256, model_id)` и пересчитываются инкрементально только при изменении документов.

## 3. Внешний OpenAI-compatible эмбеддер

```sh
VRN_NEXT_EMBED_URL=https://api.openai.com/v1 \
VRN_NEXT_EMBED_MODEL=text-embedding-3-small \
VRN_NEXT_EMBED_KEY=<token> \
docker compose up -d --build
```

## Безопасность

- Порт `8791` публикуется строго на `127.0.0.1:8791:8791`.
- Внутри контейнера `vrn-desk` запускается с `-listen 0.0.0.0 -public-host 127.0.0.1:8791`: `securityMiddleware` принимает только `Host: 127.0.0.1:8791` и `Origin: http://127.0.0.1:8791`, отклоняя любые сторонние домены (`403`).
- Контейнер работает от непривилегированного пользователя `postgres` с каталогом данных `/data` (`0700`).
