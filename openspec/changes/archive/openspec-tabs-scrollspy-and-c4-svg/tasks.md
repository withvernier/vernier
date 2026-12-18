# План реализации и проверки

## Разрешённые пути записи

- Часть R1 (`mail-ui` — вкладки OpenSpec на shadcn `Tabs`, 2-колоночный diff критериев и верхний баннер устаревшей версии плана): `openspec/changes/openspec-tabs-scrollspy-and-c4-svg/`, `web/src/openspec.tsx`, `web/src/decisions.tsx`, `web/src/inbox.tsx`, `web/src/plan-diff.css`, `web/src/style.css`, `web/test/openspec.test.tsx`, `web/test/plan-diff.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
- Часть R2 (`mail-ui` — «Паспорт документа» и оглавление `h2/h3` со Scrollspy в «Знаниях»): `web/src/markdown.tsx`, `web/src/knowledge-pane.tsx`, `web/src/knowledge.css`, `web/test/knowledge.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
- Часть R3 (`mail-ui` — интерактивная SVG-схема C4 с Pan/Zoom и экспорт в Mermaid): `web/src/c4-graph.ts`, `web/src/knowledge-map.tsx`, `web/src/knowledge.css`, `web/test/c4-graph.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`

## Реализация

### R1 — Вкладки OpenSpec, side-by-side diff критериев и верхний баннер устаревшей версии
- [ ] Обновить `web/src/openspec.tsx`: добавить чистую группировку `groupOpenSpecTabs` и рендер снимка через shadcn `Tabs` (`Предложение`, `Требования`, `ADR`, `C4`, `Все`) с сохранением переключателя «Исходник / Текст» и `SHA-256`.
- [ ] Обновить `web/src/decisions.tsx`: заменить строчный diff критериев в `Materials` на 2-колоночную сетку «Было / Стало» с пословным выделением отличий и отображением изменений `WritePaths`.
- [ ] Обновить `web/src/inbox.tsx`: поднять баннер устаревшей версии плана (`newest && newest.plan > r.plan`) и предупреждение версии в верх карточки проверки.
- [ ] Добавить адаптивные стили (включая 390px и тёмную тему) в `web/src/plan-diff.css` и `web/src/style.css`, обновить `web/test/openspec.test.tsx` и `web/test/plan-diff.test.tsx`, пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

### R2 — «Паспорт документа» и оглавление `h2/h3` со Scrollspy в «Знаниях»
- [ ] Обновить `web/src/markdown.tsx`: добавить чистую функцию `extractHeadings` (пропуск code fence, дедупликация slug) и поддержку детерминированных `id` на заголовках `h2/h3` в `DocumentText`.
- [ ] Обновить `web/src/knowledge-pane.tsx`: добавить правую липкую колонку с «Паспортом документа» (метаданные, связи C4/ADR/задач) и оглавлением `h2/h3` со Scrollspy через `IntersectionObserver`, со сворачиваемым представлением на узких экранах.
- [ ] Добавить стили в `web/src/knowledge.css`, расширить `web/test/knowledge.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

### R3 — Интерактивная SVG-схема C4 (Pan/Zoom) и экспорт в Mermaid
- [ ] Создать `web/src/c4-graph.ts`: детерминированную раскладку графа C4 `layoutC4Graph` (люди, контейнеры, компоненты, внешние системы, рёбра) и генератор `architectureToMermaid` с безопасным экранированием.
- [ ] Обновить `web/src/knowledge-map.tsx`: добавить переключатель «Карточки / Схема SVG», интерактивный SVG с Pan/Zoom/Reset и навигацией по клику на узлы, а также кнопку копирования Mermaid со статусом и резервным просмотром текста.
- [ ] Добавить стили в `web/src/knowledge.css`, создать `web/test/c4-graph.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

## Проверка

- [ ] `bun test` в `web/` (`openspec.test.tsx`, `plan-diff.test.tsx`, `knowledge.test.tsx`, `c4-graph.test.tsx` и все существующие тесты).
- [ ] `bun run build` в `web/` и `go test ./internal/desk/...`.
- [ ] Визуальная проверка в светлой/тёмной теме и на ширине 390px: вкладки OpenSpec, Scrollspy, 2-колоночный diff, SVG Pan/Zoom и копирование Mermaid без переполнения вёрстки.
- [ ] Валидация спецификации: `ctx-agent spec validate openspec-tabs-scrollspy-and-c4-svg`.
