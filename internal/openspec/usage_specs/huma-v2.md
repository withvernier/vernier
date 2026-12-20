---
dependency: Huma v2
version: v2
components: [desk, desk-orchestration, knowledge, merge]
summary: Типобезопасные HTTP-маршруты, OpenAPI 3.1 и RFC 9457 Problem Details на Huma v2 + Chi v5
---
# Huma v2 Usage Spec

## Правила использования
- Регистрируйте маршруты через `huma.Register` с явными входными/выходными Go-структурами (`json`, `path`, `query`, `header` теги) вместо ручного `json.NewDecoder`.
- Возвращайте ошибки через `huma.Error400BadRequest` / `huma.Error403Forbidden` / `huma.Error409Conflict` (формат RFC 9457 `application/problem+json`).
- Проверяйте роль субъекта через `ResolvePrincipal` на сервере; для `X-VRN-Actor: agent` привилегированные операции и зоны `private`/`confirmed` обязаны возвращать `403`.
- После изменения контрактов обновляйте OpenAPI-снимок и сгенерированный TypeScript-клиент (Orval).

## Частые ошибки
- Не доверяйте клиентским заголовкам без проверки `ResolvePrincipal` и токенов/сессии оператора.
- Не обходите Huma-валидацию сырым `http.ResponseWriter` на маршрутах, входящих в OpenAPI-контракт.
