# План реализации и проверки

## Разрешённые пути записи

- Часть R1 (`mail-ui` — модель аннотаций, Click-to-Annotate и сериализация в Markdown): `openspec/changes/review-annotations-and-decision-dock/`, `web/src/review-annotations.tsx`, `web/src/markdown.tsx`, `web/src/openspec.tsx`, `web/src/specification.tsx`, `web/src/decisions.tsx`, `web/test/review-annotations.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
- Часть R2 (`mail-ui` — поле комментария при возврате, интеграция в `ReviewSet` и Sticky `Decision Dock`): `web/src/decision-dock.tsx`, `web/src/inbox.tsx`, `web/src/review-set.tsx`, `web/src/style.css`, `web/test/decision-dock.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
- Часть R3 (`mail-ui` — триаж-хоткеи `a`/`r`, `g+<буква>` и модалка-шпаргалка `?`): `web/src/shortcuts.tsx`, `web/src/inbox.tsx`, `web/src/style.css`, `web/test/shortcuts.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`

## Реализация

### R1 — Модель точечных замечаний (Click-to-Annotate) и сериализация в Markdown
- [ ] Создать `web/src/review-annotations.tsx`: типы `AnnotationTarget` и `ReviewAnnotation`, генераторы стабильных якорей для критериев `R1..Rn`, заголовков OpenSpec и блоков кода, чистые функции `formatAnnotationsMarkdown` и `buildReturnBody`, компоненты `AnnotateTrigger`, `InlineAnnotationComposer` и `AnnotationList`.
- [ ] Обновить `web/src/markdown.tsx`, `web/src/openspec.tsx`, `web/src/specification.tsx` и `web/src/decisions.tsx`: добавить кнопку `+ Замечание` по наведению и фокусу на критериях `R1..Rn`, заголовках секций OpenSpec и блоках кода, пробросить `onAnnotate` и `highlightedAnchor`.
- [ ] Добавить модульные тесты в `web/test/review-annotations.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

### R2 — Комментарий при возврате, интеграция в `ReviewSet` и Sticky `Decision Dock`
- [ ] Создать `web/src/decision-dock.tsx`: компонент `SingleReviewDecision` с редактируемым `Textarea` комментария возврата и сериализацией замечаний в Markdown, а также липкую полосу `DecisionDock` («К решению ↓», счётчик замечаний, «Следующий запрос (N) →»).
- [ ] Обновить `web/src/inbox.tsx`: заменить отправку зашитой строки возврата на `SingleReviewDecision`, подключить состояние замечаний с переходом и подсветкой фрагмента, подключить `DecisionDock` с `IntersectionObserver`.
- [ ] Обновить `web/src/review-set.tsx`: добавить `+ Замечание` на частях `R1..Rn` с автоподстановкой в индивидуальное поле комментария возврата соответствующей части.
- [ ] Добавить стили светлой/тёмной темы в `web/src/style.css`, тесты в `web/test/decision-dock.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

### R3 — Триаж-хоткеи `a`/`r`, `g+<буква>` и модалка-шпаргалка `?`
- [ ] Создать `web/src/shortcuts.tsx`: проверку редактируемых целей `isEditableTarget`, диспетчер хоткеев `a`, `r`, chord `g+i/p/t/m/k` и `?`, а также модалку `ShortcutsDialog` на базе `@/components/ui/dialog`.
- [ ] Интегрировать `useTriageShortcuts` и `ShortcutsDialog` в `web/src/inbox.tsx` без регрессий существующих `j`/`k`/`/`/`p`/`Escape` и без обхода подтверждений L3/L4.
- [ ] Добавить стили в `web/src/style.css`, тесты в `web/test/shortcuts.test.tsx` и пересобрать `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.

## Проверка

- [ ] `bun test` в `web/` (включая `review-annotations.test.tsx`, `decision-dock.test.tsx`, `shortcuts.test.tsx` и все существующие тесты).
- [ ] `bun run build` в `web/` и `go test ./internal/desk/...`.
- [ ] Визуальная проверка в браузере (светлая/тёмная тема): добавление замечаний на R1 и секцию OpenSpec, подстановка в возврат, отображение `Decision Dock` на длинной спецификации, работа `a`, `r`, `g+i`, `?` без конфликтов с полями ввода.
- [ ] Валидация спецификации: `ctx-agent spec validate review-annotations-and-decision-dock`.
