## Единый поиск (Universal Spotlight Search)
Для поиска по письмам, задачам, OpenSpec, ADR, C4 и документам проекта используется единый Universal Spotlight Search (`Cmd+K`, `POST /api/search/universal`). Поиск работает поверх встроенного локального гибридного RAG в PostgreSQL 17 (`internal/rag`: `tsvector` + `pg_trgm` + RRF) и локального Okapi BM25 fallback ([ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)).

> Историческое примечание: раздельный поиск, кнопка «Искать в OpenViking», внешний демон OpenViking и профиль CTX Hub полностью удалены по [ADR-0026](../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md).

## Проверка локального поиска
Нажмите `Cmd+K` и введите `worktree` (или выполните `vrn agent search 'worktree'`). В выдаче раскройте результат и сверьте название, путь ресурса и привязку к коммиту Git (`commit SHA` и `SHA-256`). Результат поиска сам по себе не меняет ни одного критерия.

## При отказе индекса и приватность
При недоступности БД подключается локальный Okapi BM25 fallback, а диагностика ошибки отображается рядом с поиском, оставляя локальные письма доступными. Письма зоны `private` и вложения исключены из общего индекса.
