# Проектирование: исправление регрессий вёрстки Decision Cockpit

1. **Сетка `#day` (`web/src/mail-workspace.css`, `web/src/theme.css`, `web/src/inbox.tsx`, `web/src/day-view.tsx`)**:
   - Убрать `col-span-full` с `<main data-day-pane="true">`; оформить `.day-pane` через явное размещение в сетке `.mailbox.workspace[data-workspace-mode="day"]`:
     - `>= 1200px`: `grid-template-columns: var(--rail) minmax(0, 1fr); grid-template-rows: minmax(0, 1fr);`, `.folder-rail` в `grid-column: 1; grid-row: 1;`, `.day-pane` в `grid-column: 2; grid-row: 1; background: var(--ui-paper); border-radius: 15px;`.
     - `760–1199px`: `.folder-rail` сверху (`grid-row: 1`), `.day-pane` в `grid-column: 1 / -1; grid-row: 2;`.
     - `<= 759px`: `.day-pane` в `grid-column: 1 / -1; grid-row: 1;`, `.folder-rail` снизу (`grid-row: 2`).
   - В `DayView`: использовать токены Почты (`var(--ui-paper)`, `var(--ui-panel)`, `var(--ui-line)`), скрывать нулевые токены/стоимость и пустые зоны по умолчанию (показывать детали по запросу `<details>` или когда данные ненулевые).
2. **Сегменты задач и счётчики (`web/src/inbox.tsx`, `web/src/style.css`)**:
   - Единая 3-колоночная компактная строка `.task-segment-bar` (`Открытые`, `Готовые`, `Закрытые`) с `white-space: nowrap`, без переноса на 3 строки; счётчик `Открытые` строго через `isOpenTask(r.task)` (без групп `kind === "group"`).
   - Кнопка `Выбрать` аккуратно выровнена в заголовке списка/группы, не ломая сегменты.
3. **Компактный маркер риска в узкой строке (`web/src/risk-badge.tsx`, `web/src/sections.tsx`)**:
   - В `RowInfo` показывать компактную иконку/точку риска `RiskDot` (14 px с `title`), чтобы текст `Результат` никогда не обрезался до `Pe...`. В правой карточке ревью оставить полный `ReviewRiskSummary` + `RiskPill`.
4. **Полная навигация в вертикальном сайдбаре (`web/src/sections.tsx`, `web/src/inbox.tsx`)**:
   - Показывать все привычные разделы (`Входящие`, `Предложения`, `Задачи`, `Переписка`, `День`, `Знания`) без скрытия в пустом вертикальном сайдбаре, оставляя чистые бейджи и 1-кнопочный переключатель темы.
