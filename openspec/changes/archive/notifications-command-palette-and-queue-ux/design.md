# Дизайн: уведомления L1–L3, умный ⌘K с OpenViking, CopyChip и эргономика очереди

## Границы C4 и затронутые модули

Изменения затрагивают компоненты **`desk`** (опциональный системный уведомитель ОС) и **`mail-ui`** (браузерный Push, `⌘K`, `<CopyChip>`, подсветка кода, эргономика очереди, черновики, цитирование, тема и проверка пересечений `write-paths`).

### 1. Push/Desktop-уведомления L1–L3 (`internal/desk/notify.go`, `cmd/ctx-desk/main.go`, `web/src/notifications.ts`)

- **Серверные нативные уведомления ОС (`desk`, opt-in)**:
  - В `cmd/ctx-desk/main.go` добавляется флаг `-notify` (по умолчанию `false`, либо `CTX_NEXT_NOTIFY=1`).
  - В `internal/desk/notify.go` вводится интерфейс `Notifier` и безопасная реализация `OSNotifier`:
    - Событие `NotifyEvent{Level: "L1"|"L2"|"L3", Key, Title, Body, Rev}` формируется после успешной фиксации транзакции в `App.change` (`internal/desk/http.go`) для новых ожидающих запросов:
      - `L1`: письмо с `options` (вопрос агента),
      - `L2`: новый план, подача результата или неимпортированное предложение,
      - `L3`: запрос критического изменения (`critical`).
    - Личные письма (`private = true`) никогда не отправляют свой текст в уведомления.
    - Отправка выполняется асинхронно в фоновой горутине с таймаутом 3 с, дедупликацией по ключу события и защитой от shell-инъекций (прямой `exec.CommandContext` без `sh -c`: `osascript` на macOS с передачей аргументов через `argv`, `notify-send` на Linux; если утилита отсутствует, ошибка логируется один раз и не ломает сервер).
- **Браузерный Push с колокольчиком и `BroadcastChannel` (`web/src/notifications.ts`)**:
  - Кнопка-колокольчик в навигации/шапке управляет opt-in флагом в `localStorage("ctx-next-notify-enabled")`. Запрос `Notification.requestPermission()` вызывается исключительно по явному клику пользователя.
  - Чистая функция `diffPendingNotifications(prev: State | undefined, next: State): NotifyCandidate[]` находит вновь появившиеся ожидающие элементы `L1–L3`, исключая `private`-текст.
  - При включённых уведомлениях фоновый опрос `/api/revision` в `web/src/inbox.tsx` продолжает выполняться и когда `document.hidden === true` (с щадящим интервалом 8–10 с), чтобы обнаруживать новые запросы в скрытой вкладке.
  - Координация между несколькими открытыми вкладками одного origin выполняется через `BroadcastChannel("ctx-next-notify")` + метку дедупликации `localStorage` (`ctx-next-notify-seen:<eventId>`): первая вкладка, объявившая `claim`, показывает `new Notification(...)` и рассылает подтверждение, остальные вкладки пропускают дубль. Клик по уведомлению вызывает `window.focus()` и `choose(event.key)`.

### 2. Умный `⌘K` с действиями, `<mark>` и живым поиском OpenViking (`web/src/command-palette.tsx`)

- Модальная палитра на базе `@/components/ui/dialog`, открывается по `Cmd+K` / `Ctrl+K` (и кнопке в шапке списка).
- **Секция «Действия»** (фильтруется по запросу, всегда доступна при пустой строке):
  - «Следующий запрос» (прыжок к следующему ожидающему элементу в `lists.inbox` с отображением счётчика),
  - «Сменить тему» (переключение `Светлая → Тёмная → Системная` с подписью текущего режима),
  - «Обновить почту» (вызов `refresh()`),
  - быстрые переходы в разделы («Входящие», «Предложения», «Задачи», «Переписка», «Знания»).
- **Секция «Почта и задачи»**: локальный поиск через `searchMail` с подсветкой совпадений `<mark>` (`highlight` из `web/src/mail-search.tsx`).
- **Секция «OpenViking»**:
  - При наличии `state.scope` и запросе от 2 символов запускается debounced (300 мс) `POST /api/search` с `AbortController`, отменяющим устаревший запрос при новом вводе.
  - Выводятся хиты `hits` с подсветкой совпадений `<mark>` в `Title` и `Abstract`, URI и версией; при статусе `unconfigured` / ошибке выводится диагностическая строка из ответа без блокировки локальных результатов.
- Полная клавиатурная навигация (`ArrowUp`, `ArrowDown`, `Enter`, `Escape`).

### 3. Единые `<CopyChip>` и блоки кода с шапкой и подсветкой синтаксиса (`web/src/copy-chip.tsx`, `web/src/code-highlight.ts`, `web/src/markdown.tsx`)

- **`<CopyChip>` (`web/src/copy-chip.tsx`)**:
  - Принимает `value`, опциональный `display` (например, короткий 7-символьный SHA при полном 40-символьном значении для копирования), `kind: "task" | "sha" | "branch" | "path"`, и `ariaLabel`.
  - По клику копирует `value` в `navigator.clipboard.writeText`, переводит иконку в состояние галочки «Скопировано» на 1.5 с, останавливает всплытие клика внутри кликабельных карточек (`stopPropagation`).
  - Используется для ключей задач (`CTX-NNN`), коммитов SHA (`inbox.tsx`, `review-set.tsx`, `merge-mail.tsx`), веток (`branch`) и путей записи в `web/src/write-paths.tsx`.
- **Блоки кода и подсветка синтаксиса (`web/src/code-highlight.ts`, `web/src/markdown.tsx`)**:
  - Чистый токенизатор `tokenizeCode(code: string, lang?: string): CodeToken[]` поддерживает базовые грамматики (`go`, `ts`/`tsx`/`js`, `sql`, `json`, `yaml`, `bash`/`sh`, `diff`) и возвращает массив типизированных токенов (`keyword`, `string`, `comment`, `number`, `type`, `plain`), рендеря их как обычные React `<span>` без `dangerouslySetInnerHTML` (безопасно к XSS и CSP).
  - В `DocumentText` (`web/src/markdown.tsx`) fenced-блоки кода оборачиваются в `.code-block` с шапкой: название языка + кнопка копирования кода в 1 клик.

### 4. Эргономика очереди, черновики, цитирование, 3-режимная тема и пересечение `write-paths`

- **Индикатор «Ждёт N ч» (`web/src/queue-ux.ts`, `web/src/sections.tsx`)**:
  - Чистая функция `formatWaitAge(isoDate: string, nowMs?: number)` возвращает компактную метку (`Ждёт < 1 ч`, `Ждёт 3 ч`, `Ждёт 2 д`) и уровень срочности (`normal` / `warn` ≥ 24 ч) для ожидающих карточек во входящих.
- **Фильтры очереди (`web/src/queue-ux.ts`, `web/src/inbox.tsx`)**:
  - Над списком «Входящие» отображается компактная полоса фильтров:
    - по уровню участия: `Все`, `L1`, `L2`, `L3` (определяется через `readerKind(row).level`),
    - по типу работы: `Все`, `Планы`, `Приёмка`, `Слияния`.
  - Фильтры комбинируются предсказуемо, показывают счётчик совпадений и сбрасываются одной кнопкой.
- **Прогресс-бар групп задач (`web/src/queue-ux.ts`, `web/src/sections.tsx`, `web/src/sidebar.tsx`)**:
  - Чистая функция `taskGroupProgress(task, tasks)` вычисляет `{ done, total, percent }` для групп (`kind === "group"` по дочерним задачам `parent === task.id`) и для задач с частями `parts`. Рендерится доступный `<div role="progressbar" aria-valuenow={...}>`.
- **Сохранение черновиков в `sessionStorage` (`web/src/queue-ux.ts`, `web/src/inbox.tsx`, `web/src/thread.tsx`)**:
  - Черновики ответов (`Map<number, ReplyDraft>`) и черновики новых веток задачи (`taskDrafts`) сериализуются в `sessionStorage` под ключом `ctx-next-drafts:<project>` (с проверкой доступности `sessionStorage` и обработкой `QuotaExceededError`). При перезагрузке страницы черновики автоматически восстанавливаются; после успешной отправки очищаются из памяти и `sessionStorage`.
- **Кнопка «Цитировать» (`web/src/letter-list.tsx`, `web/src/queue-ux.ts`, `web/src/inbox.tsx`)**:
  - Рядом с кнопкой «Ответить» в `LetterList` добавляется кнопка «Цитировать».
  - Чистая функция `formatQuote(sender: string, body: string)` преобразует текст письма в Markdown-цитату (`> **Автор:**\n> строка 1\n> строка 2\n\n`), открывает `Composer` на это письмо, вставляет цитату в черновик и переводит фокус в конец поля ввода.
- **3-режимная тема с CSP-совместимым anti-FOUC (`web/src/theme.ts`, `internal/desk/ui/theme-init.js`, `internal/desk/ui/index.html`, CSS)**:
  - Поскольку `internal/desk/http.go` задаёт строгий заголовок `Content-Security-Policy: default-src 'self'; ...` без `'unsafe-inline'` для скриптов, anti-FOUC реализуется через отдельный миниатюрный синхронный скрипт `internal/desk/ui/theme-init.js`, подключённый в `<head>` файла `internal/desk/ui/index.html` до `/style.css` и `/app.js`.
  - Скрипт читает `localStorage.getItem("ctx-next-theme")` (`light` | `dark` | `system`, по умолчанию `system`), вычисляет итоговую тему по `matchMedia("(prefers-color-scheme: dark)")` и синхронно выставляет `data-theme` и класс `.dark` на `<html>` до первой отрисовки.
  - В `web/src/theme.ts` реализован React-хук `useTheme()` с подпиской на изменение системной темы; в нижней части `.folder-rail` и в `⌘K` доступен 3-режимный переключатель. Все CSS-файлы (`style.css`, `knowledge.css`, `plan-diff.css`) получают полную палитру переменных для `.dark` / `[data-theme="dark"]`.
- **Предупреждение о пересечении `write-paths` до утверждения (`web/src/write-paths.tsx`, `web/src/inbox.tsx`)**:
  - Чистая функция `pathsOverlap(a: string, b: string): boolean` нормализует пути и определяет пересечения: точное совпадение, вложенность файла в каталог (`dir/` и `dir/a.ts`) или вложенность каталогов (`web/src/` и `web/src/ui/`).
  - Чистая функция `detectWritePathOverlaps(planRows: PlanRow[], currentTaskId: string, allTasks: Task[]): WritePathOverlap[]` проверяет:
    1. пересечения путей между частями `R1..Rn` внутри одного плана;
    2. пересечения путей плана с открытыми/непринятыми частями других активных задач в том же репозитории (`task.repo`).
  - В карточке ожидающего плана (`inbox.tsx`) до кнопок «Утвердить» показывается заметный предупреждающий баннер (`role="status"`) со списком конфликтующих пар и путей, а сами пересекающиеся пути получают визуальную подсветку внутри `<WritePaths>`.

## Граничные случаи и инварианты

- При выключенном `-notify` сервер `ctx-desk` никогда не запускает внешние команды ОС (`osascript`/`notify-send`).
- Если браузер не поддерживает `Notification` или `BroadcastChannel` (или в тестовой среде Bun/SSR), модуль уведомлений безопасно переходит в режим no-op без исключений.
- При ошибке `sessionStorage` (приватный режим или переполнение квоты) ввод черновика продолжает работать в оперативной памяти без сбоя UI.
- Предупреждение о пересечении `write-paths` носит информационно-предупреждающий характер до утверждения и не подменяет серверную проверку `check-write` (ADR-0003).
- Anti-FOUC скрипт `/theme-init.js` полностью соответствует CSP `default-src 'self'` и не требует `'unsafe-inline'` для скриптов.

## План проверки

1. `go test ./internal/desk/... ./cmd/ctx-desk/...`: тесты `internal/desk/notify_test.go` (L1/L2/L3 события, opt-in выключен по умолчанию, исключение `private`, дедупликация).
2. `bun test` в `web/`:
   - `web/test/notifications.test.tsx` — выбор новых L1–L3 событий, фильтрация `private`, дедупликация `BroadcastChannel`;
   - `web/test/command-palette.test.tsx` — группа «Действия», подсветка `<mark>`, debounced поиск OpenViking;
   - `web/test/copy-chip.test.tsx` — `<CopyChip>` для задач/SHA/веток/путей и токенизатор подсветки кода;
   - `web/test/write-paths.test.tsx` — обнаружение пересечений `write-paths` (точные файлы, каталоги, соседние задачи) и подсветка;
   - `web/test/queue-ux.test.tsx` — «Ждёт N ч», фильтры `L1–L3` и `Планы/Приёмка/Слияния`, прогресс-бар групп, `sessionStorage`-черновики, цитирование `> …`, 3-режимная тема.
3. `bun run build` в `web/` и проверка встроенных файлов `internal/desk/ui/` (`app.js`, `style.css`, `index.html`, `theme-init.js`).
4. Визуальная проверка в браузере (светлая/тёмная тема): черновик переживает reload, «Цитировать» вставляет `> …`, `CopyChip` копирует SHA/путь, `⌘K` показывает действия и хиты OpenViking, пересекающиеся `write-paths` подсвечиваются до утверждения, нет FOUC при перезагрузке в тёмной теме.
