# agent-inbox Delta Specification (coordinator-agent)

## ADDED Requirements

### Requirement: Событийный Event Coalescer с приоритетами P0..P3 и бюджетом вмешательств

Компонент `coordinator` SHALL принимать поток событий Desk через Event Coalescer, схлопывать повторяющиеся события в пределах настраиваемого окна `coalesce_window_ms` (по умолчанию `3000ms`, верхний предел `15000ms`), выполнять немедленный сброс (`0ms`) для приоритета `P0` (`operator_message`, `taint`, `breaker_tripped`) и подавлять запуск хода Chief Coordinator при неизменном `state_digest` и отсутствии `operator_message`.

#### Scenario: Схлопывание шторма событий P2/P3 и немедленный приоритет P0

- **WHEN** за 1500ms поступает серия из 10 событий `mail`/`git` по одной задаче, а затем приходит событие приоритета `P0` (`taint` или `operator_message`)
- **THEN** события `P2`/`P3` дедуплицируются по `(kind, entity_key)` в один батч со счётчиком `collapsed_count`, а событие `P0` немедленно закрывает окно ожидания и передаёт батч на синтез хода Chief Coordinator

#### Scenario: Подавление холостого хода при неизменном state_digest

- **WHEN** Event Coalescer получает фоновое событие `P3`, при котором вычисленный `state_digest` совпадает с `input_digest` последнего завершённого хода и в батче отсутствует `operator_message`
- **THEN** Event Coalescer не запускает новый ход Chief Coordinator и не создаёт новых Action Cards

### Requirement: Выполнение Chief Coordinator на Per-Turn CLI Resume с эфемерным синтезом и границами Progent

Сервер `vrn-desk` и компонент `coordinator` SHALL запускать Chief Coordinator серией ограниченных ходов (`turn`) через Per-Turn CLI Resume (`coordinator_session.cli_session_id`) с эфемерным пакетом контекста `CoordinatorTurnPacket <= 16 KiB`, очищенным окружением без `VRN_OPERATOR_TOKEN`/`VRN_CONNECTOR_TOKEN` и ролью `X-VRN-Actor: agent`. При достижении `max_turns_per_session` или ошибке возобновления CLI-сессии сервер MUST закрывать сессию со статусом `compacted`/`failed` и стартовать новую сессию со свёрткой активных задач и открытых карточек.

#### Scenario: Сохранение cli_session_id и автоматическая свёртка при достижении лимита ходов

- **WHEN** Chief Coordinator завершает `max_turns_per_session` ходов подряд в рамках одной `coordinator_session` либо внешний CLI возвращает ошибку на флаг `--resume`
- **THEN** текущая запись `coordinator_session` переводится в `compacted` (или `failed`) с сохранением `compaction_summary`, а следующий ход запускается в новой сессии без потери открытых Action Cards

#### Scenario: Изоляция привилегий Chief Coordinator от операторских действий и записи в Git

- **WHEN** процесс Chief Coordinator пытается вызвать операторский эндпоинт (`/api/coordinator/chief/*`, `/api/coordinator/cards/*/decide`, `/api/pair/*`, `/api/git/merge`) или прочитать переменную `VRN_OPERATOR_TOKEN`
- **THEN** сервер отклоняет HTTP-запрос со статусом `403 Forbidden`, а `BuildAgentEnv` гарантирует отсутствие операторских и коннекторных токенов в окружении дочернего процесса

### Requirement: Встроенный справочник навыка coordinator-chief.md в skills.FS и индексе SKILL.md

Пакет `skills` SHALL встраивать справочник `skills/vernier/references/coordinator-chief.md` через `//go:embed all:vernier` и возвращать путь `references/coordinator-chief.md` в `skills.ListSkillFiles()`, а `skills/vernier/SKILL.md` MUST содержать явную ссылку на `references/coordinator-chief.md` в таблице справочников.

#### Scenario: Проверка встраивания и индексации справочника coordinator-chief.md

- **WHEN** выполняются `skills.ListSkillFiles()`, `skills.ReadFile("vernier/references/coordinator-chief.md")` и проверка ссылок в `skills/vernier/SKILL.md`
- **THEN** справочник присутствует в отсортированном списке `skills.FS`, читается непустым UTF-8 документом и проиндексирован в `skills/vernier/SKILL.md` без сиротских файлов
- Test: `skills/embed_test.go#TestListSkillFilesAndReadFile`
