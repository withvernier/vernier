# Дизайн: Click-to-Annotate, комментарий при возврате и Sticky Decision Dock

## Границы C4 и затронутые модули

Изменения локализованы в компоненте **`mail-ui`** (`web/src/`, `web/test/`, `internal/desk/ui/`). Бэкенд `desk` уже принимает произвольный `body` в `POST /api/action` с `action: "return"` и `reason` в `action: "decide"`, поэтому расширение серверного API не требуется.

### 1. Модель аннотаций и Click-to-Annotate (`web/src/review-annotations.tsx`)

- **Типы данных**:
  - `AnnotationKind = "criterion" | "heading" | "code"`.
  - `AnnotationTarget = { anchorId: string; kind: AnnotationKind; label: string; quote?: string; partKey?: string }`.
  - `ReviewAnnotation = { id: string; target: AnnotationTarget; text: string; createdAt: number }`.
- **Генерация стабильных якорей**:
  - Критерий плана: `anchorId = "ann-crit-" + partKey` (например, `ann-crit-R1`), метка `R1`.
  - Заголовок секции OpenSpec: `anchorId = "ann-spec-" + slug(filePath + "-" + headingText + "-" + index)`, метка `<короткий путь файла> § <заголовок>` (например, `proposal.md § Зачем` или `specs/mail/spec.md § Новые требования`).
  - Блок кода: `anchorId = "ann-code-" + slug(scope) + "-" + index`, метка `<контекст> · код #N`.
- **Интеграция в рендер**:
  - `web/src/specification.tsx` (`CriteriaList`) получает опциональный проп `onAnnotate?: (target: AnnotationTarget) => void` и `highlightedAnchor?: string`. Каждый элемент `<li>` критерия `R1..Rn` получает `id={anchorId}`, data-атрибут `data-annotated` и кнопку `+ Замечание` (видимую при `:hover` и `:focus-within`, а на сенсорных экранах доступную без hover).
  - `web/src/markdown.tsx` (`DocumentText`) получает опциональные `annotationScope?: string` и `onAnnotate?: (target: AnnotationTarget) => void`. Кастомные рендереры `h2`, `h3`, `h4` и `pre` добавляют стабильный `id`, класс `.annotatable` и кнопку `+ Замечание`, не меняя экранирование HTML и не допуская инъекций.
  - `web/src/openspec.tsx` (`OpenSpec`, `SnapshotFile`) и `web/src/decisions.tsx` (`Materials`, `Specification`) пробрасывают `onAnnotate` и `annotationScope={doc.path}` в `DocumentText` и в заголовок каждого документа снимка.
- **Сериализация в Markdown**:
  - Чистая функция `formatAnnotationsMarkdown(annotations: ReviewAnnotation[]): string` формирует маркированный список:
    ```markdown
    - **[R1]** Уточнить обработку пустого ответа
    - **[proposal.md § Зачем]** Добавить ссылку на ADR-0005
    ```
  - Чистая функция `buildReturnBody(freeText: string, annotations: ReviewAnnotation[]): string` объединяет свободный комментарий и список замечаний без дублирования, возвращая очищенный Markdown для передачи в `body` команды `return`.
- **Переход и подсветка фрагмента**:
  - В списке собранных замечаний (`AnnotationList`) каждое замечание имеет кнопку перехода к `anchorId`, редактирования и удаления.
  - Клик по ссылке находит элемент `document.getElementById(anchorId)`, при необходимости раскрывает родительский `<details>` (если документ OpenSpec свёрнут), вызывает `scrollIntoView({ behavior: "smooth", block: "center" })` и на 1800 мс выставляет `highlightedAnchor`, применяя CSS-подсветку `.annotation-flash`.

### 2. Редактируемое поле возврата и `ReviewSet` (`web/src/decision-dock.tsx`, `web/src/inbox.tsx`, `web/src/review-set.tsx`)

- **Одиночная проверка (`SingleReviewDecision` в `web/src/decision-dock.tsx`)**:
  - Заменяет жёсткий вызов `run({ action: "return", id: r.id, body: "Доработать план" })` в `web/src/inbox.tsx`.
  - Показывает список добавленных замечаний (`AnnotationList`) и блок возврата с редактируемым `<Textarea>` (раскрывается при клике на «Вернуть на доработку», по хоткею `r` или автоматически при добавлении первого точечного замечания).
  - Поддерживает предпросмотр итогового Markdown возврата и валидацию: отправка возврата требует непустого текста комментария либо минимум одного замечания (с понятной подсказкой, если оба пусты).
  - Состояние замечаний и текста возврата привязано к `r.id` в `Map<number, SingleReviewDraft>`. При смене версии (`r.id` обновился фоновым поллингом) старые замечания не отправляются молча на новую версию — сохраняется черновик текста с явным предупреждением о смене версии (в духе ADR-0002 и ADR-0005).
- **Пакетная проверка (`web/src/review-set.tsx`)**:
  - На карточке каждой части `R_k` (заголовок критерия и блоки кода описания) доступна кнопка `+ Замечание`.
  - Добавление замечания к части `R_k` переводит её выбор в `return` (`setPartChoice(..., "return")`) и дописывает форматированную строку замечания в `partReasonOf(draft, r.id)` через `setPartReason`, не затрагивая решения соседних частей.

### 3. Sticky `Decision Dock` и триаж-хоткеи (`web/src/decision-dock.tsx`, `web/src/shortcuts.tsx`)

- **`DecisionDock`**:
  - Рендерится внутри `.postmain` над нижней кромкой области чтения для ожидающих карточек (`item.pending`), когда основной блок `.choices` скрыт за пределами viewport (отслеживается `IntersectionObserver` относительно `.reading-pane`; при отсутствии `IntersectionObserver` в SSR/среде тестов используется детерминированный флаг `visible`).
  - Содержит:
    1. Кнопку «К решению ↓» — прокручивает `.reading-pane` к `#decision-choices` и переводит фокус на блок действий.
    2. Индикатор «Замечаний: K» (при `K > 0`) — прокручивает к списку замечаний.
    3. Кнопку «Следующий запрос (N) →» — вычисляет следующий ожидающий элемент очереди (исключая текущий) и переходит к нему через `choose(...)`; при `N === 0` кнопка скрыта или помечена как «Очередь пуста».
- **Триаж-хоткеи (`web/src/shortcuts.tsx`)**:
  - Чистая функция `isEditableTarget(target: EventTarget | null): boolean` возвращает `true` для `HTMLInputElement`, `HTMLTextAreaElement`, `HTMLSelectElement`, элементов с `isContentEditable` и внутри `[role="dialog"]` (кроме `Escape` и закрытия шпаргалки `?`).
  - Чистая машина состояний `resolveTriageShortcut`:
    - `a`: для одиночной ожидающей L2-проверки (без публикации в Jira и без критического L3/L4-подтверждения) запускает утверждение; для L3/L4, Jira-публикации или пакетного `ReviewSet` прокручивает к блоку решения и фокусирует кнопку подтверждения без обхода явного подтверждения.
    - `r`: для ожидающей одиночной проверки открывает поле комментария возврата, прокручивает к нему и фокусирует `<Textarea>` (без мгновенной отправки).
    - Chord `g` + вторая клавиша в течение 800 мс: `g+i` → `#inbox`, `g+p` → `#proposals`, `g+t` → `#tasks`, `g+m` → `#mail`, `g+k` → `#knowledge` (если открыт проект `state.project`).
    - `?` (`e.key === "?"`): открывает/закрывает `ShortcutsDialog` (на базе `@/components/ui/dialog`) со сгруппированной шпаргалкой всех горячих клавиш (`j/k`, `a`, `r`, `g+i/p/t/m/k`, `/`, `p`, `Escape`, `?`).
  - Все существующие хоткеи (`j`, `k`, `ArrowDown`, `ArrowUp`, `/`, `p`, `Escape`) сохраняются без регрессий.

## Граничные случаи и инварианты

- Нажатие `a`, `r`, `g`, `?` при фокусе в поле поиска, поле комментария возврата, composer ответа или inline-форме замечания никогда не перехватывается.
- Свёрнутый блок `<details>` в снимке OpenSpec автоматически раскрывается при переходе к замечанию внутри него.
- Режимы светлой и тёмной темы используют CSS-переменные и достаточный контраст для `.decision-dock`, `.annotate-btn` и `.annotation-flash`.
- При узком экране (390px) `Decision Dock` не перекрывает текст (добавляется `padding-bottom` к `.postbody`) и переносит второстепенные подписи без горизонтального скролла.

## План проверки

1. `bun test` в `web/`:
   - `web/test/review-annotations.test.tsx` — генерация якорей, сериализация замечаний в Markdown, рендер кнопок `+ Замечание` на `R1..Rn`, заголовках OpenSpec и блоках кода;
   - `web/test/decision-dock.test.tsx` — редактируемый возврат с замечаниями, запрет отправки пустой заглушки, интеграция в `ReviewSet`, расчёт счётчика «Следующий запрос (N) →» и рендер `DecisionDock`;
   - `web/test/shortcuts.test.tsx` — `a`, `r`, chord `g+i/p/t/m/k`, `?`, игнорирование в полях ввода, отсутствие обхода L3/L4.
2. Сборка бандла: `bun run build` в `web/` с обновлением `internal/desk/ui/app.js` и `internal/desk/ui/style.css`.
3. Визуальная проверка в браузере (светлая/тёмная тема, длинная спецификация): добавление замечаний к R1 и секции OpenSpec, подстановка в причину возврата, видимость `Decision Dock`, работа `a`, `r`, `g+i`, `?`.
4. `go test ./internal/desk/...` для проверки встроенных ресурсов UI.
