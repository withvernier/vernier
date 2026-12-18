---
task: CTX-189
adrs: [ADR-0004, ADR-0006]
---
# Reflexion Check в arch check и карте C4: сверка реальных импортов Go/TS с architecture.yaml

## Why

Сегодня `ctx-agent arch check` проверяет только синтаксис `openspec/architecture.yaml`, наличие файлов кода и объявления трассируемых функций, но не проверяет, соответствуют ли реальные зависимости между компонентами в коде (`import` в Go и TypeScript/TSX) объявленным связям `relations`. Из-за этого архитектурный дрейф (необъявленные зависимости между компонентами C4 или «мёртвые» связи в `architecture.yaml`) остаётся невидимым до ручного аудита.

## What Changes

- Реализовать статический анализатор Reflexion Model (`internal/openspec/reflexion.go`) поверх `go/parser` и сканера импортов TypeScript/TSX для сопоставления фактических межкомпонентных импортов с `relations` в `openspec/architecture.yaml` и классификации их на `convergences` (совпадения), `divergences` (необъявленные импорты в коде) и `absences` (объявленные межкомпонентные связи без импорта в коде).
- Добавить флаг `-reflexion` (и `-strict` для ненулевого кода возврата при наличии `divergences`) в `ctx-agent arch check` (`internal/agentcli/catalog.go`).
- Добавить расчёт сводки Reflexion Check в ответ `GET /api/knowledge` (`internal/desk/knowledge.go`) и отобразить блок Reflexion (счётчики `convergences` / `divergences` / `absences` и список расхождений) на странице карты C4 в Почте (`web/src/knowledge.ts`, `web/src/knowledge-map.tsx`).
- Покрыть анализатор, CLI, Desk API и UI unit/интеграционными тестами.

## Impact

Затронутые компоненты C4: `spec-catalog`, `agent`, `desk`, `mail-ui`. Обратная совместимость: `arch check` без `-reflexion` сохраняет прежнее поведение, поле `reflexion` в `/api/knowledge` аддитивное и опциональное.
