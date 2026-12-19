# Запуск Vernier в Docker

`Dockerfile` и `docker-compose.yml` упаковывают `vrn-desk` (с встроенным PostgreSQL 17, `pg_trgm` и `git`) от непривилегированного пользователя `postgres` и опциональный локальный сервис `ollama` для семантических эмбеддингов.

## 1. Базовый запуск (встроенный лексический поиск PostgreSQL 17)

```sh
docker compose up -d --build
```

Интерфейс и API доступны на `http://127.0.0.1:8791`. Для другого публичного порта задайте `VRN_PORT`, например `VRN_PORT=9456 docker compose up -d --build`. Порт внутри контейнера по-прежнему `8791`.

## 2. Полный гибридный режим с локальным Ollama (`bge-m3`)

```sh
VRN_EMBED_URL=http://ollama:11434 \
VRN_EMBED_MODEL=bge-m3 \
VRN_EMBED_ALLOW_INSECURE_HTTP=1 \
docker compose --profile semantic up -d --build
```

При первом запуске `ollama-pull` скачает модель `bge-m3` в том `ollama_models`. Векторы чанков кэшируются в PostgreSQL (`search_chunk_embeddings`) по `(content_sha256, model_id)` и пересчитываются инкрементально только при изменении документов.

Проверить итоговую конфигурацию без запуска контейнеров можно той же командой с `docker compose --profile semantic config` вместо `docker compose --profile semantic up -d --build`. У сервиса `vrn-desk` должны быть заданы `VRN_EMBED_URL=http://ollama:11434` и `VRN_EMBED_ALLOW_INSECURE_HTTP=1`.

## 3. Внешний OpenAI-compatible эмбеддер

Задайте `EMBEDDING_TOKEN` в окружении перед запуском.

```sh
VRN_EMBED_URL=https://api.openai.com/v1 \
VRN_EMBED_MODEL=text-embedding-3-small \
VRN_EMBED_KEY="$EMBEDDING_TOKEN" \
docker compose up -d --build
```

## Безопасность

- Compose публикует порт только на `127.0.0.1` и задаёт ожидаемый `Host` через `VRN_DOCKER_PUBLIC_HOST`. Когда API проверяет `Origin`, ожидается HTTP-адрес с тем же портом.
- Healthcheck запрашивает `GET /readyz` через внутренний порт с тем же `Host`. После открытия базы Desk возвращает `204 No Content`. Запросы к API используют обычную авторизацию.
- При запуске образа напрямую с другим публичным портом задайте `VRN_DOCKER_PUBLIC_HOST` в окружении контейнера, чтобы сервер и healthcheck использовали один адрес.
- Контейнер работает от непривилегированного пользователя `postgres` с каталогом данных `/data` (`0700`).
