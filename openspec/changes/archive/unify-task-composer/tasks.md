# Задачи реализации

## R1: Убрать кнопку «Написать» в карточке задачи и унифицировать нижний блок ввода

### Реализация

- [ ] В `web/src/conversation.tsx` выделить или расширить общий компактный нижний блок ввода (`.quick-answer` / `.answer-sheet` / `.answer-line`) с однострочным `Textarea`, круглой кнопкой отправки (`<ArrowUp />`), кнопкой очистки черновика (`<X />`) и отправкой по `Cmd/Ctrl+Enter` для режима первого сообщения в задачу (`action: "receive"` с `task` и темой из `task.title` до 160 символов).
- [ ] В `web/src/thread.tsx` (`TaskThread`) удалить кнопку «Написать» / «Новая тема» / «Свернуть» / «Черновик» из `.thread-head`, состояние `compose` и отдельную форму `.task-dock` с полем темы; всегда рендерить в `dock` единый нижний блок ввода — существующий `mail.composer(...)` при наличии ветки обсуждения (`taskReply`) или компактный блок ввода задачи, если обсуждений ещё нет.
- [ ] Сохранить в `web/src/thread.tsx` фильтры «Все / Документы и решения / Переписка», переключатель порядка писем (`ThreadOrder`), отображение пустого состояния `.thread-empty`, приватную фильтрацию и совместимость API черновиков (`clearTaskDraft`, `hydrateTaskDrafts`, `getTaskDrafts`).
- [ ] Проверить и при необходимости синхронизировать интеграцию в `web/src/inbox.tsx` (`taskDock`, очистка черновика `clearTaskDraft` при `action: "receive"`, фокус `.quick-answer textarea`).
- [ ] В `web/src/style.css` удалить устаревшие правила `.task-dock` и `.thread-head button[aria-expanded]`, убедившись, что нижний блок ввода задачи корректно использует стили `.quick-answer`.
- [ ] Пересобрать фронтенд-артефакты `internal/desk/ui/app.js` и `internal/desk/ui/style.css` (`cd web && bun run build`).

### Проверка

- [ ] Обновить и дополнить тесты в `web/test/thread.test.tsx`:
  - отсутствие кнопок «Написать» / «Новая тема» в шапке `TaskThread`;
  - сохранение фильтров «Все / Документы и решения / Переписка» и порядка сообщений;
  - отображение единого нижнего блока ввода для задачи без сообщений (однострочный `Textarea`, круглая кнопка отправки, `Cmd/Ctrl+Enter`, сохранение/очистка черновика, отправка `action: "receive"` с `task` и `title` из `task.title` до 160 символов);
  - отображение существующего `Composer` при наличии обсуждения в задаче.
- [ ] Прогнать `cd web && bun test` и `cd web && bun run build`.
- [ ] Прогнать `ctx-agent spec validate unify-task-composer`.

## Утверждённые пути записи

- **R1**: `openspec/changes/unify-task-composer/`, `web/src/thread.tsx`, `web/src/conversation.tsx`, `web/src/inbox.tsx`, `web/src/style.css`, `web/test/thread.test.tsx`, `internal/desk/ui/app.js`, `internal/desk/ui/style.css`
