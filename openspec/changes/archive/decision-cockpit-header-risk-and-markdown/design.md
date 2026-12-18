# Проектирование: Decision Cockpit (Волна 2)

1. **4-вкладочная шапка (`web/src/sections.tsx`, `web/src/inbox.tsx`, `web/src/mail-workspace.css`)**:
   - Верхние вкладки: `Входящие`, `Задачи`, `День`, `Знания`. Внутренние маршруты `#proposals` и `#mail` продолжают работать и открываются из `⌘K` и прямых ссылок.
   - Переключатель темы заменяется на 1 компактную кнопку-иконку (цикл `light -> dark -> system`, `aria-label` с текущим режимом).
   - На вкладке «День» отображается спокойная зелёная точка-индикатор, если `activeRunsCount > 0`.
   - Захардкоженные `#48566c`, `white`, `#e8ecf2` в `mail-workspace.css` заменяются на CSS-переменные темы (`var(--ui-copy)`, `var(--ui-paper)`, `var(--ui-hover)` и др.).
2. **RiskPill и TL;DR-полоса (`web/src/risk-badge.tsx`, `web/src/model.ts`, `web/src/sections.tsx`, `web/src/inbox.tsx`)**:
   - Добавить тип `RiskProfile` и `risks?: Record<string, RiskProfile>` в `State` (`web/src/model.ts`).
   - Вынести чистый компонент `RiskPill` + `ReviewRiskBanner` (`web/src/risk-badge.tsx`) и подключить его в строках очереди и шапке ревью (`low` -> спокойный чип, `medium` -> янтарный, `high` -> коралловый + раскрытые причины риска).
3. **Inbox Zero → Пульс дня (`web/src/inbox.tsx`, `web/src/day-view.tsx`)**:
   - При пустой очереди «Входящие» показывать компактную сводку активных запусков, последних слияний и кнопку открыть «День».
4. **Markdown inline `code` (`web/src/markdown.tsx`, `web/src/style.css`)**:
   - Проверить рендеринг inline `<code>` vs блочного `<pre><code>` в `web/src/markdown.tsx` и `web/src/style.css`, гарантировав, что одиночный inline `<code>` не становится `display: block` и не переносит строку.
