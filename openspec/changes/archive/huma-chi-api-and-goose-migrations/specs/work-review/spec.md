# work-review Delta Specification

## ADDED Requirements

### Requirement: Типизированный JSON API ctx-desk на Huma v2 и Chi

Локальный сервер `ctx-desk` SHALL обслуживать все JSON-маршруты (`/api/state`, `/api/revision`, `/api/knowledge`, `/api/git/{sha}`, `/api/plan-diff/{id}`, `/api/action`, `/api/find`, `/api/search`, `/api/check-write`, `/api/check-outcome`, `/api/git/merge`) через Huma v2 и Chi с декларативной валидацией, единым маппингом ошибок `400/403/409/422/500`, сохранением обратной совместимости клиентов Web UI и CLI и обязательной проверкой заголовков безопасности (`Host`, `Origin`, `X-CTX-Desk`, `Sec-Fetch-Site`). Не-JSON маршруты (`GET /`, `GET /files/{id}/{name}`, `/mcp`) SHALL обслуживаться роутером Chi напрямую без JSON-обёртки.

#### Scenario: Защита локальных JSON-маршрутов и единый маппинг ошибок

- **WHEN** клиент отправляет запрос на `/api/*` без `X-CTX-Desk: 1`, с чужим `Origin` или `Sec-Fetch-Site: cross-site`, либо передаёт устаревшую ревизию / некорректный ввод
- **THEN** сервер отклоняет неавторизованный запрос с HTTP 403 до разбора тела, а ошибки бизнес-логики и валидации маппит в `400/409/422/500` (`application/problem+json`) без утечки внутренних деталей при 500

#### Scenario: Обратная совместимость клиентов Web UI, CLI и не-JSON маршрутов

- **WHEN** `ctx-agent` и Web UI читают `/api/revision`, `/api/state`, выполняют `/api/action`, запрашивают статику `GET /`, бинарный PDF `GET /files/{id}/{name}` или `/mcp`
- **THEN** `/api/revision` возвращает скалярное число ревизии, все не-JSON маршруты сохраняют исходный `Content-Type`, а клиенты корректно извлекают текст ошибки из `application/problem+json`
