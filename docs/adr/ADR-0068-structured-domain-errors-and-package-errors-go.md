---
status: proposed
affects_c4: [security, desk-shared, desk, desk-orchestration, desk-transaction, agent, coordinator, gitcheck, knowledge, rag, research, plugins-host, spec-catalog, skill-catalog]
capabilities: [spec-governance, work-review, worktree-git, desk-workbench, coordinator-waves, context-sources]
---

# ADR-0068: Структурированные доменные ошибки (`internal/errx`) и соглашение `<package>/errors.go`

> Опирается на [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md), [ADR-0031](ADR-0031-desk-package-boundaries.md), [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md), [ADR-0055](ADR-0055-bidirectional-mcp-published-results-and-bound-actions.md), [ADR-0065](ADR-0065-unified-layered-configuration.md) и [ADR-0067](ADR-0067-vendor-agnostic-plugin-platform.md).

## Контекст

По мере роста Vernier количество внешних границ и доменных пакетов существенно увеличилось: ошибки одновременно пересекают HTTP API Desk (Problem Details / JSON), CLI (`vrn` / `vrn agent`), MCP-поверхность (`ADR-0055`), интерактивные плагины мессенджеров (`chat.interactive`, `ADR-0067`) и нативные клиенты (`web/`, `Vernier.app`). При этом работа с ошибками в Go-кодовой базе развивалась стихийно:

1. **Отсутствие единого контракта структурированной ошибки вне `internal/desk`.**
   - В `internal/desk/deskkit/errors.go` уже существует `deskkit.Error` с категориями `ErrorKind` и маппингом на HTTP-статусы, но в нём нет стабильного машинного кода (`Code`) и явного разделения между безопасным пользовательским сообщением (`Public`) и внутренней диагностикой (`Cause`).
   - Независимые пакеты вне Desk (`internal/gitcheck`, `internal/coordinator`, `internal/plugins`, `internal/rag`, `internal/research`, `internal/eval`, `internal/agentcli`) не могут импортировать `internal/desk/deskkit` из-за C4-границ (`openspec/architecture.yaml`) и вынуждены возвращать неструктурированные `errors.New`/`fmt.Errorf`.
2. **Риск утечки внутренних деталей на внешних границах.**
   - Без явного поля `Public` HTTP-хендлеры, чат-плагины и MCP рискуют отдавать наружу сырой `err.Error()` с текстами SQL/PostgreSQL, путями файловой системы, аргументами подпроцессов или сетевыми адресами.
3. **Хрупкий парсинг строк и разрыв цепочки причин.**
   - Проверки вида `strings.Contains(err.Error(), ...)` привязывают бизнес-логику к формулировке текста ошибки и ломаются при локализации или уточнении сообщения.
   - Оборачивание через `fmt.Errorf("...: %v", err)` вместо `%w` разрывает цепочку `errors.Is`/`errors.As`, лишая вызывающий код возможности надёжно классифицировать первопричину.
4. **Разбросанность публичных ошибок по файлам пакета.**
   - Sentinel-ошибки (`Err...`) и типизированные ошибки (`...Error`) объявляются в произвольных файлах пакета, что затрудняет аудит публичного контракта отказов как человеку, так и агентам.

Необходимо закрепить единый стандарт работы с ошибками в репозитории, объединяющий идиомы Go (**Uber Go Style Guide**: sentinel `Err...`, custom `...Error`, `%w`, запрет парсинга `err.Error()`) и принцип **Failure is Your Domain** (Ben Johnson): разделение категории отказа, стабильного машинного кода, безопасного публичного сообщения и внутренней причины.

## Решение

### 1. Листовой пакет `internal/errx` (0 внешних зависимостей)

Вводится тонкий, не имеющий внешних и внутренних зависимостей пакет `internal/errx` (только Go stdlib: `errors`, `fmt`, `net/http`, `strings`):

- **Категория `Kind`:** перечисление `KindInternal`, `KindBadRequest`, `KindUnauthorized`, `KindForbidden`, `KindNotFound`, `KindConflict`, `KindPreconditionFailed`, `KindUnprocessableEntity`, `KindNotImplemented`, `KindBadGateway`, `KindServiceUnavailable` с методами `HTTPStatus() int` и `String() string`. Нулевое значение — `KindInternal` (`500 Internal Server Error`, fail-closed).
- **Структура `errx.Error`:**
  - `Kind Kind` — транспортно-независимая категория ошибки;
  - `Code string` — стабильный машинный код (`snake_case` или namespaced-ключ `desk.error.*` / `chat.error.*` / `schedule.error.*` / `merge.error.*`), пригодный для программной обработки, телеметрии, UI/CLI и поиска шаблона в каталоге `internal/i18n`;
  - `Public string` — безопасное для показа пользователю fallback-сообщение без SQL, путей ФС, токенов и stack trace;
  - `Params map[string]string` — безопасные именованные параметры подстановки (`{task}`, `{branch}`, `{cmd}` и т. д.) для локализации на границах без импорта `internal/i18n`;
  - `Cause error` — внутренняя первопричина для логов и цепочки `Unwrap()`.
- **Совместимость со стандартной библиотекой:**
  - `Error() string` формирует диагностическую строку для логов (`Code`, `Public`, `Cause`) и nil-безопасна;
  - `Unwrap() error` возвращает `Cause` для `errors.Is` / `errors.As`;
  - `Is(target error) bool` сопоставляет `*errx.Error` по равенству указателей либо по совпадению непустых `Code`, позволяя объявлять пакетные sentinel-ошибки через `errx.NotFound("task_not_found", ...)` и оборачивать их в рантайме без мутации оригинала;
  - `HTTPStatus() int` возвращает канонический HTTP-статус категории (`200 OK` для `nil`).
- **Конструкторы и шорткаты:**
  - `New(kind Kind, code, public string) *Error`;
  - `Wrap(kind Kind, code, public string, cause error) *Error`;
  - `WrapSentinel(sentinel *Error, cause error) *Error` (клонирует sentinel вместе с `Params` и прикрепляет `cause`, не мутируя sentinel);
  - `(*Error).WithParams(params map[string]string) *Error` (возвращает копию ошибки с объединёнными `Params` без мутации исходной ошибки и карты вызывающего кода; пустые ключи отбрасываются);
  - шорткаты по категориям: `BadRequest`, `Unauthorized`, `Forbidden`, `NotFound`, `Conflict`, `PreconditionFailed`, `UnprocessableEntity`, `Internal`, `NotImplemented`, `BadGateway`, `Unavailable`.
- **Граничные хелперы (fail-closed):**
  - `PublicMessage(err error) (string, bool)` извлекает безопасное `Public`-сообщение. Для `nil`, неклассифицированных ошибок и ошибок `KindInternal` без явного `Public` возвращает `("", false)` — внутренние причины никогда не протекают наружу автоматически;
  - `CodeOf(err error) string` возвращает первый непустой машинный код из цепочки `*errx.Error`;
  - `ParamsOf(err error) map[string]string` возвращает защитную копию первой непустой карты `Params` из цепочки `*errx.Error` (останавливаясь fail-closed на `KindInternal` без явных `Params`);
  - `KindOf(err error) (Kind, bool)` возвращает категорию внешней `*errx.Error`;
  - `HTTPStatusOf(err error) int` возвращает HTTP-статус (`200` для `nil`, `500` для неклассифицированных ошибок).
- **Размещение на C4-карте (`openspec/architecture.yaml`):** `internal/errx` регистрируется в базовом листовом компоненте `security` (наряду с `internal/security`, `internal/runtimeconfig` и `internal/vernieruri`), так как обеспечивает границу безопасной санитизации пользовательских сообщений и не имеет исходящих зависимостей. Это позволяет `desk-shared` (`internal/desk/deskkit`) и остальным доменным компонентам использовать `internal/errx` без появления новых циклических или незадекларированных рёбер в `vrn agent arch check -reflexion -strict`.

### 2. Соглашение `<package>/errors.go` для доменных пакетов

Каждый доменный пакет, имеющий публичный контракт отказов (ошибки, на которые полагаются вызывающие пакеты или внешние границы), придерживается единого соглашения:

1. **Единая точка объявления:** все экспортируемые ошибки пакета размещаются в файле `<package>/errors.go`.
2. **Sentinel-ошибки `Err...`:** неизменяемые маркеры для `errors.Is` именуются с префиксом `Err` (например, `ErrTaintBlocked`, `ErrTaskNotFound`, `ErrLeaseExpired`). Для ошибок, пересекающих внешние границы, рекомендуется объявлять их через `errx.NotFound` / `errx.Conflict` / `errx.Forbidden` и оборачивать в точках возврата через `errx.WrapSentinel(Err..., cause)`.
3. **Типизированные ошибки `...Error`:** когда вызывающему коду нужны структурированные поля контекста (например, путь, конфликтная ревизия, имя поля), в `<package>/errors.go` объявляется структура с суффиксом `Error`, реализующая `Error() string` и `Unwrap() error` (а при необходимости — совместимость с `*errx.Error`).
4. **Неэкспортируемые детали:** локальные диагностические ошибки без контракта для вызывающей стороны остаются внутренними и оборачиваются контекстом через `fmt.Errorf("action: %w", err)` или `errx.Wrap(...)`.

### 3. Обязательные правила гигиены ошибок

Для всего production-кода под `internal/**` и `cmd/**` фиксируются три жёстких правила:

- **Запрет `strings.Contains(err.Error(), ...)` и разбора текста ошибки:** ветвление бизнес-логики, ретраев и маппинга статусов выполняется строго через `errors.Is`, `errors.As`, `errx.CodeOf` и `errx.KindOf`. Строка `err.Error()` предназначена только для логов и диагностики.
- **Сохранение цепочки причин (`%w`):** при оборачивании ошибок через `fmt.Errorf` в доменном коде обязательно использовать `%w` (или `errx.Wrap` / `errx.WrapSentinel`). Использование `%v`/`%s` для `error` допускается только на границе явного отсечения секретов/недоверенных данных или в тестовых ассертах.
- **Исключение «log and return»:** функция либо обрабатывает и логирует ошибку на границе (HTTP/CLI/воркер), либо оборачивает её контекстом и возвращает наверх — без дублирования одной и той же ошибки на каждом слое стека.

### 4. Перевод ошибок на внешних границах

| Внешняя граница | Что отдаётся клиенту / пользователю | Куда уходит `Cause` / `err.Error()` |
| --- | --- | --- |
| **HTTP API (`internal/desk/routes`, `internal/desk/deskkit`)** | HTTP-статус из `errx.HTTPStatusOf` / `deskkit.Error.HTTPStatus()`, машинный `code` (`errx.CodeOf`), клиентский `detail` строго из `errx.PublicMessage` (иначе безопасный fallback `deskkit.InternalAPIErrorMessage`). | Структурированный лог сервера (с санитизацией секретов). |
| **CLI (`cmd/vrn`, `internal/agentcli`)** | Читаемое сообщение из `errx.PublicMessage` (в JSON-режиме — поля `code` и `error`), детерминированный ненулевой код выхода. | Расширенная диагностика — только в локальном stderr/debug-выводе без утечки секретов. |
| **Интерактивные поверхности / Telegram (`chat.interactive`, `ADR-0067`)** | Строго `errx.PublicMessage(err)` или безопасный локализованный fallback; запрещена передача SQL, путей и stderr подпроцессов в мессенджер. | Журнал хоста `vrn-desk` / `plugindesk`. |
| **MCP (`internal/desk/integrations`, `ADR-0055`)** | Структурированный код отказа (`errx.CodeOf`) и безопасный текст `errx.PublicMessage` в рамках 2D IFC (`ADR-0011`, `ADR-0050`). | Аудит и лог сервера Desk. |

### 5. i18n-контракт ошибок (`Code`, `Params`, границы и канонические логи)

Для согласования структурированных ошибок с двухъярусной матрицей локализации из [ADR-0028](ADR-0028-i18n-and-multilingual-docs.md) (9 локалей: `en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) вводятся четыре обязательных инварианта:

1. **`Code` как стабильный ключ i18n.**
   - Машинный код `errx.Error.Code` (и зеркальное `deskkit.Error.Code`) одновременно служит программным идентификатором отказа и ключом шаблона в каталогах `internal/i18n/locales/*.json` (например, `desk.error.*`, `chat.error.*`, `schedule.error.*`, `merge.error.*`, `cli.error.*`).
   - Сам `code` в JSON/API/MCP-ответах и телеметрии **никогда не переводится** — локализуется исключительно человекочитаемый текст сообщения.
   - Если для `Code` отсутствует запись в каталоге `internal/i18n`, локализатор детерминированно откатывается к безопасному `errx.PublicMessage(err)`, а при его отсутствии — к безопасному локализованному fallback по категории `Kind`.
2. **Параметры подстановки `Params` без связывания домена с `internal/i18n`.**
   - `errx.Error.Params` (`map[string]string`) и проброшенное `deskkit.Error.Params` (метод `WithParams`, извлечение `errx.ParamsOf`, проброс в `AsErrx` / `FromErrx` / `WrapSentinel`) передают именованные значения плейсхолдеров (`{task}`, `{branch}`, `{cmd}`, `{field}` и др.), совместимые с `i18n.T(locale, key, params)`.
   - Пакет `internal/errx` остаётся листовым (0 внешних и внутренних зависимостей) и **не импортирует `internal/i18n`**; обратное однонаправленное ребро `skill-catalog -> security` позволяет `internal/i18n` читать `Code`, `Kind`, `Public` и `Params` через хелперы `errx`.
   - Значения в `Params` являются пользовательскими данными, попадающими в ответ границы: запрещено записывать в `Params` секреты, токены, SQL-тексты, внутренние пути файловой системы и сырой `err.Error()`.
3. **Перевод строго на внешних границах.**
   - Доменные пакеты (`internal/desk/*`, `internal/gitcheck`, `internal/coordinator`, `internal/plugins`, `internal/rag`, `internal/research` и др.) конструируют ошибки через `errx` / `deskkit` с `Code`, `Params` и безопасным fallback `Public`, **не зная локали пользователя** и не вызывая `i18n.T` внутри доменной логики.
   - Перевод выполняется исключительно на внешних границах — HTTP API Desk (`Accept-Language` / выбор пользователя), CLI (`VRN_LANG` / `LC_ALL` / `LANG`), `chat.interactive` (Telegram) и MCP — через `i18n.LocalizeError(loc, err)` и `i18n.LocalizePublicError(loc, err)`.
   - Локализатор сохраняет fail-closed инвариант: для `KindInternal` без явного безопасного контракта и для неклассифицированных драйверных ошибок (`sql`, `pgconn`, `os`, `net`) наружу отдаётся только обобщённое локализованное сообщение, а `errx.ParamsOf` не извлекает параметры из обёрнутой внутренней причины поверх `KindInternal`.
4. **Канонические (нелокализованные) логи и дайджесты.**
   - Журналы сервера, аудит, трассировки, строка `err.Error()`, цепочка `Cause`, машинные поля (`code`, `kind`, `status`) и криптографические дайджесты (`evidence_sha256` и др.) остаются **каноническими и нелокализованными**.
   - Смена локали оператора или клиента не должна изменять формат записей в логах, поисковые сигнатуры инцидентов и воспроизводимость проверок.

### 6. Интеграция с `deskkit.Error`, `internal/i18n` и будущий AST-страж `arch.error-hygiene`

Внедрение выполняется инкрементально без поломки существующего API:

1. **Этап R1 (данная ADR и ядро `internal/errx`):** публикация `ADR-0068`, обновление `docs/adr/README.md`, регистрация `internal/errx` в `openspec/architecture.yaml`, реализация `internal/errx/errors.go` и полное тестовое покрытие в `internal/errx/errors_test.go`.
2. **Этап R2 (интеграция `internal/desk/deskkit`):** добавление поля `Code` в `deskkit.Error`, совместимость `deskkit.Error` с `internal/errx` (`errors.As`/`errors.Is`/`Unwrap` и `errx.PublicMessage`/`CodeOf`/`KindOf`) с сохранением 100% обратной совместимости текущих конструкторов, `HTTPStatus`, `Stale`, `MissingConfirmation` и `ErrTaintBlocked`.
3. **Этап i18n-контракта (`Params` и `internal/i18n/errors.go`):** добавление `Params` (`WithParams`, `ParamsOf`) в `internal/errx` и проброс в `internal/desk/deskkit` (`WithParams`, `AsErrx`, `FromErrx`), регистрация C4-ребра `skill-catalog -> security` в `openspec/architecture.yaml`, реализация `i18n.LocalizeError` / `i18n.LocalizePublicError` и наполнение ключей доменных ошибок во всех 9 каталогах `internal/i18n/locales/*.json` с зелёным `TestCatalogCompleteness`.
4. **Последующие волны и AST-страж `arch.error-hygiene`:** постепенное приведение доменных пакетов к `<package>/errors.go` и добавление детерминированного Go AST-стража **`arch.error-hygiene`** в `internal/openspec` (по модели brownfield ratchet `arch.env-hygiene` из [ADR-0065](ADR-0065-unified-layered-configuration.md)). Страж будет механически запрещать появление новых:
   - проверок `strings.Contains(err.Error(), ...)` / `strings.HasPrefix(err.Error(), ...)` в production-коде `internal/**`;
   - потерь цепочки причин (`fmt.Errorf` с `%v`/`%s` для значения типа `error` вместо `%w`) вне явно разрешённых границ санитизации.

## Рассмотренные альтернативы

1. **Подключение сторонней библиотеки ошибок (`pkg/errors`, `cockroachdb/errors`, `samber/oops`).**
   - Отклонено: стандартная библиотека Go (`errors.Is`, `errors.As`, `errors.Join`, `%w`) закрывает механику цепочек без внешних зависимостей, а тонкий stdlib-пакет `internal/errx` полностью контролирует fail-closed семантику `PublicMessage`, `Kind` и `Code` без раздувания дерева зависимостей.
2. **Использование `internal/desk/deskkit` напрямую из всех пакетов репозитория.**
   - Отклонено: `deskkit` принадлежит серверному компоненту `desk-shared` (`container: server`) и содержит HTTP-хелперы и специфичные для Desk константы (`WriteJSON`, `Stale`, `ErrTaintBlocked`). Его импорт из `agent`, `gitcheck`, `rag` или `plugins-host` нарушил бы C4-границы (`ADR-0031`).
3. **Отказ от единого `internal/errx` в пользу разрозненных `errors.New` в каждом пакете.**
   - Отклонено: не решает проблему безопасного разделения `Public` и `Cause` на границах HTTP/CLI/Telegram/MCP и вынуждает каждый транспорт писать собственные хрупкие таблицы маппинга.

## Последствия

- **Положительные:**
  - Единый, предсказуемый и безопасный по умолчанию (fail-closed) контракт ошибок для всего репозитория.
  - Стабильные машинные коды `Code` и категории `Kind`, не зависящие от текста локализованного сообщения.
  - Прозрачная интроспекция контракта отказов любого доменного пакета в одном файле `<package>/errors.go`.
  - Подготовленный фундамент для механического AST-стража `arch.error-hygiene` по модели ratchet.
- **Ограничения и компромиссы:**
  - В переходный период сосуществуют `deskkit.Error` и `errx.Error`, связанные мостом совместимости (Этап R2), до полного выравнивания вызовов на границах.
  - Разработчикам и агентам требуется явно различать внутреннюю диагностику (`Cause`) и безопасное сообщение (`Public`), не копируя `err.Error()` в поле `Public`.

## Проверка

- Валидация ADR и ссылок C4/OpenSpec: `vrn agent spec validate`
- Модульные тесты `internal/errx` с детектором гонок: `go test -race -count=1 ./internal/errx/...`
- Проверка C4-границ и эрозии: `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion -base main`
- Проверка генератора портала документации: `go test -tags pagesgen -count=1 ./scripts`
- На этапе R2: `go test -race -count=1 ./internal/desk/deskkit/...`
- На этапе i18n-контракта: `go test -race -count=1 ./internal/errx/... ./internal/desk/deskkit/... ./internal/i18n/...`
