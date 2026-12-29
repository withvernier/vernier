---
status: accepted
affects_c4: [desk, desk-orchestration, plugin-api, plugins-host, ui-desk, ui-hq, macos-shell, agent, spec-catalog]
capabilities: [context-sources, desk-workbench, coordinator-waves, work-review, spec-governance]
---

# ADR-0067: Вендор-независимая плагинная платформа и интерактивные поверхности (Interactive Surfaces)

> Развивает и уточняет [ADR-0064](ADR-0064-out-of-process-plugin-platform.md), [ADR-0053](ADR-0053-thin-clients-and-remote-cli-hooks-mcp.md), [ADR-0054](ADR-0054-external-signals-shared-context-and-pluggable-memory.md) и [ADR-0060](ADR-0060-unified-task-actionability-and-next-step-projection.md); сохраняет инварианты [ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0011](ADR-0011-2d-ifc-monotonic-pretool-and-spokes.md), [ADR-0025](ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md), [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md) и [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md).

## Контекст

[ADR-0064](ADR-0064-out-of-process-plugin-platform.md) заложил фундамент изолированных out-of-process плагинов поверх `vernier.plugin.rpc/v1` и `Manifest v1`. Однако при быстром наращивании интеграций в ядро Desk (`internal/desk/` и `internal/desk/plugindesk/`) просочилась вендорная специфика конкретных сервисов:

1. **Спецслучаи мессенджеров внутри ядра Desk.** В `internal/desk/plugindesk/` накопился целый слой Telegram-специфичных файлов, RPC-методов и констант (`telegram_bridge.go`, `telegram_cards.go`, `telegram_commands.go`, `telegram_format.go`, `telegram_merge_reload.go`, `telegram_questions.go`, `telegram_state_store.go`, `telegram_state_wire.go`, `telegram_wave.go`, `DefaultTelegramPluginID`, жёстко зашитый секрет `"bot_token"`, вызовы `telegram/poll_once`, `telegram/reply`, `telegram/ack_callback`, `telegram/chat_action`, а также генерация Telegram HTML-тегов и `InlineKeyboardMarkup` непосредственно в ядре). Подключение Slack, Discord, Matrix или Microsoft Teams в такой модели вынудило бы дублировать весь мост и бизнес-логику заново.
2. **Персональные мосты внешних источников по вендорам.** Отдельные мосты вроде `github_bridge.go` и `confluence_bridge.go` дублируют опрос курсоров, хранение состояния и доставку сигналов (`Signal v1`) в ядре для каждого внешнего трекера или базы знаний вместо единого обнаружения по capability манифеста.
3. **Риск расхождения бизнес-логики между клиентскими поверхностями.** Web UI (`web/`), нативная оболочка macOS (`Vernier.app`), плагин Telegram, будущие плагины Slack/Discord, webview в IDE и CLI (`vrn`) оперируют одними и теми же инженерными сценариями (решения на гейтах A1–A4, слияние, перезагрузка проекта, управление волнами, диалог с Chief Coordinator). Когда оркестрация ретраев при `409 Conflict`, подтверждение A4-слияния или проверка границ проекта реализуется отдельно в мосте мессенджера и отдельно в Web UI, возникают поведенческие расхождения и дублирование политики безопасности.

Необходимо зафиксировать канонический архитектурный принцип вендор-независимой плагинной платформы и единых интерактивных поверхностей Vernier.

## Решение

### 1. Принцип 1 — Ноль вендорных исключений в ядре (Zero Vendor Special Cases in Core)

Ядро `vrn-desk` (`internal/desk/`, `internal/desk/plugindesk/`, `internal/plugins/`) не знает имён конкретных мессенджеров, трекеров и внешних платформ:

- **Единое обнаружение по capabilities манифеста.** Любой мессенджер (Telegram, Slack, Discord, Matrix, Teams) и любой внешний источник/трекер (GitHub, Confluence, Jira, Linear) является равноправным out-of-process плагином, обнаруживаемым строго по набору capabilities в `Manifest v1`: `chat.interactive`, `sensor.poll`, `sources.search` / `source.provide`, `tools.exec` / `tools.provide`, `notify.send`.
- **Декларативные секреты без хардкода ключей.** Ядро не знает имён вроде `"bot_token"` или `DefaultTelegramPluginID`: хост читает список требуемых секретов исключительно из манифеста (`required_secrets` / `permissions.secrets` и полей `secret: true` в `config_schema`) и доставляет их в изолированный процесс через AEAD `fd:3` ([ADR-0064](ADR-0064-out-of-process-plugin-platform.md)).
- **Универсальное хранение состояния мостов.** Вендорные таблицы и схемы хранения курсоров/корреляций заменяются единой таблицей PostgreSQL 17 `plugin_bridge_state(project_id, plugin_id, state_json)` с изоляцией по проекту и идентификатору плагина.

### 2. Принцип 2 — Интерактивные поверхности и UI как клиент-плагин (`DeskSurfaceFacade`)

Web UI (`web/`), macOS-оболочка (`Vernier.app`), плагины мессенджеров (`chat.interactive`), IDE webview и CLI (`vrn`) рассматриваются как **тонкие интерактивные поверхности (Interactive Surfaces)** поверх одного и того же headless-движка Desk:

| Слой | Ответственность | Что строго запрещено |
| --- | --- | --- |
| **Headless Desk Core + `DeskSurfaceFacade`** | Единственный источник истины и бизнес-логики: транзакционные решения на гейтах, ретрай `409 Conflict`, A4 single/batch merge (`MergeOffer`), strict-project reload (`ReloadOffer`), управление волнами (`WaveState`), карточки решений (`DecisionCard`), телеметрия разработчика/агентов без слежки (`DeveloperTelemetry`, [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)), ходы Chief (`ChiefTurn`), 2D IFC (`private = project-human-only`, [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md)) и `A0-as-Oracle` ([ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md)). | Генерация HTML, Telegram `parse_mode`, `InlineKeyboardMarkup`, Slack Block Kit, Discord Embeds, ANSI-кодов или любых вендорных структур разметки. |
| **Interactive Surfaces (Web UI, macOS shell, `chat.interactive` plugins, IDE, CLI)** | Тонкий рендеринг семантических проекций и передача намерений пользователя в `DeskSurfaceFacade`: React-компоненты в Web UI, Telegram HTML + `InlineKeyboardMarkup` внутри `plugins/telegram`, Slack Block Kit внутри `plugins/slack`, Embeds внутри `plugins/discord`, текстовый/TUI вывод в CLI. | Дублирование транзакционных правил, обход гейтов A0–A4, собственный расчёт допусков/конфликтов, доступ к `private`-данным в обход серверного ACL. |

Такое разделение гарантирует, что Web UI сам выступает эталонным клиентом того же headless-ядра, что и любой out-of-process плагин интерактивной поверхности.

### 3. Контракт capability `chat.interactive` (`pkg/pluginapi/chat_interactive.go`)

В zero-dependency leaf-модуль `pkg/pluginapi` (100% Go stdlib) вводится транспортно-независимая capability `chat.interactive` и пять канонических JSON-RPC 2.0 методов:

| Метод JSON-RPC | Назначение | Ключевые семантические структуры |
| --- | --- | --- |
| `chat/poll_once` | Опрос входящих событий мессенджера по непрозрачному курсору | `ChatPollOnceParams` (`cursor`, `timeout_seconds`, `limit`) -> `ChatPollOnceResult` (`events []ChatInboundEvent`, `next_cursor`). `ChatInboundEvent` передаёт нормализованный `kind` (`message`, `command`, `action`, `reply`, `decision`, `input`), `channel_scope` (`private` \| `group`), идентификаторы корреляции (`task_key`, `question_id`, `review_id`, `rev`) и временную метку `occurred_at`. |
| `chat/reply` | Отправка семантического ответа или карточки с кнопками | `ChatReplyParams` (`channel_id`, `thread_id`, `reply_to_message_id`, `text`, `format`: `plain` \| `markdown`, `buttons [][]ChatButton`, `awaiting_input_kind`, `correlation_id`, `review_id`, `rev`) -> `ChatReplyResult` (`message_id`, `delivered`). |
| `chat/edit_message` | Обновление ранее отправленного сообщения и его кнопок | `ChatEditMessageParams` (`channel_id`, `message_id`, `text`, `format`, `buttons [][]ChatButton`) -> `ChatEditMessageResult` (`message_id`, `edited`). |
| `chat/typing` | Индикация активности/набора текста в канале | `ChatTypingParams` (`channel_id`, `action` со значением по умолчанию `"typing"`) -> `ChatTypingResult` (`ok`). |
| `chat/ack_action` | Подтверждение обработки интерактивного действия (нажатия кнопки) | `ChatAckActionParams` (`action_event_id`, `message_id`, `decision_key`, `accepted`, `ack_text`, `awaiting_input_kind`, `review_id`, `rev`) -> `ChatAckActionResult` (`ok`). |

Ключевые правила контракта `chat.interactive`:
- **Только семантика в ядре:** `format` допускает строго `plain` или `markdown` (HTML и вендорная разметка отвергаются валидатором `Validate()`).
- **Структурированные действия `ChatButton`:** каждая кнопка несёт `label`, `action_data` (по умолчанию до `64` байт для совместимости с жёсткими лимитами мессенджеров, с возможностью явной настройки предела до `256` байт) и семантический стиль `style` (`primary` | `secondary` | `danger`), без управляющих символов.
- **Перевод в транспорт — обязанность плагина:** конвертация `markdown` -> Telegram HTML / Slack mrkdwn / Discord Markdown и `[][]ChatButton` -> `InlineKeyboardMarkup` / Block Kit Actions выполняется строго внутри процесса конкретного плагина.

### 4. План миграции в 4 волны и статический страж `arch check`

Переход выполняется инкрементально без простоя существующих интеграций:

1. **Волна 1 (Фундамент и dual-mode):** фиксация `ADR-0067`, добавление `chat.interactive` и unit-тестов в `pkg/pluginapi/chat_interactive.go`, а также dual-mode поддержка в `plugins/telegram` (новые методы `chat/*` с локальным рендерингом Markdown + `ChatButton` в Telegram HTML + `InlineKeyboardMarkup` работают параллельно с legacy `telegram/*`).
2. **Волна 2 (`ChatBridgeManager` + `plugin_bridge_state` + `DeskSurfaceFacade`):** внедрение обобщённого `ChatBridgeManager` поверх `chat.interactive`, миграция состояния на универсальную таблицу `plugin_bridge_state(project_id, plugin_id, state_json)` и выделение единого `DeskSurfaceFacade` для всех интерактивных поверхностей (Web UI, CLI, чат-плагины).
3. **Волна 3 (`SourceSignalBridgeManager`):** замена вендорных мостов `github_bridge.go` и `confluence_bridge.go` единым `SourceSignalBridgeManager`, работающим с любыми плагинами `sensor.poll` / `sources.search` / `source.provide` через общую таблицу состояния и конвейер `Signal v1`.
4. **Волна 4 (Очистка legacy и механический страж `arch check`):** удаление legacy-алиасов `telegram/*`, `telegram_format.go` и остаточных вендорных файлов из `internal/desk/`; добавление статической проверки в `vrn agent arch check` (по модели ratchet `arch.env-hygiene` из [ADR-0065](ADR-0065-unified-layered-configuration.md)), механически запрещающей вендорные имена и спецслучаи (`telegram`, `slack`, `discord`, `github`, `confluence`, `bot_token`) в ядре `internal/desk/`.

## Альтернативы и последствия

| Вариант | Причина отклонения | Выбранный подход |
| --- | --- | --- |
| Оставить отдельные мосты `telegram_*`, `slack_*`, `github_*` в `internal/desk/plugindesk/` | Линейный рост дублирования бизнес-логики, таблиц состояния и багов в ядре на каждого нового вендора. | Обнаружение по capabilities (`chat.interactive`, `sensor.poll`, `sources.search`), универсальные менеджеры и `plugin_bridge_state`. |
| Передавать готовый HTML или вендорную разметку из Desk в чат-плагин | Протекает специфика конкретного API мессенджера в ядро и ломает совместимость со Slack/Discord/Matrix/CLI. | Семантический `plain`/`markdown` и типизированные `[][]ChatButton` в `pkg/pluginapi`; рендеринг строго внутри плагина. |
| Разрешить клиентам (Web UI, Telegram, CLI) реализовывать собственную оркестрацию merge/reload/409 retry | Порождает расхождение политики безопасности и поведения между поверхностями. | Единый `DeskSurfaceFacade` в ядре Desk + тонкие интерактивные поверхности поверх семантических проекций. |

- **Положительные последствия:**
  - Подключение нового мессенджера (Slack, Discord, Matrix, Teams) или внешнего источника требует только написания изолированного out-of-process плагина без единой правки в ядре `internal/desk/`.
  - Бизнес-логика решений, слияний, перезагрузки и 2D IFC централизована в `DeskSurfaceFacade` и проверяется один раз.
  - `pkg/pluginapi` сохраняет инвариант нулевых внешних зависимостей (100% Go stdlib).
- **Компромиссы и ограничения:**
  - В течение Волн 1–3 поддерживается временный dual-mode (`chat/*` рядом с legacy `telegram/*`), чтобы не нарушать работающие сценарии до полного переключения `ChatBridgeManager`.
  - Семантический поднабор (`plain`/`markdown` + `ChatButton`) сознательно ограничивается общим знаменателем интерактивных поверхностей, исключая непереносимые вендорные виджеты в ядре.

## Проверка

- `vrn agent spec validate` — валидация структуры `ADR-0067`, ссылок `affects_c4` и возможностей OpenSpec.
- `cd pkg/pluginapi && go test -race -count=1 ./...` — проверка pure-stdlib инварианта `pkg/pluginapi`, всех структур и валидаторов `chat.interactive` (`pkg/pluginapi/chat_interactive_test.go`).
- `vrn agent arch check -reflexion -strict` и `vrn agent arch check -erosion -base main` — контроль C4-границ и порогов сложности/размера.
- На последующих волнах: parity-тесты `plugins/telegram` (Волна 1 R2), интеграционные тесты `ChatBridgeManager` / `DeskSurfaceFacade` / `plugin_bridge_state` (Волна 2), тесты `SourceSignalBridgeManager` (Волна 3) и статический вендор-страж `arch check` (Волна 4).
