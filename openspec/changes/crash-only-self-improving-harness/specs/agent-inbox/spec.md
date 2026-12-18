# agent-inbox Delta Specification (crash-only-self-improving-harness)

## ADDED Requirements

### Requirement: Атомарный resumed_by_dispatch_id, fallback протухшей CLI-сессии и монотонный watchdog

Компоненты `desk` и `coordinator` SHALL защищать `resumeDispatch` атомарной колонкой `coordinator_dispatch.resumed_by_dispatch_id` (миграция 021, CAS `WHERE resumed_by_dispatch_id IS NULL`), выполнять автоматический fallback в свежую CLI-сессию в том же worktree при ошибке `--resume` с записью события `session_resume_fallback` и измерять `IdleTimeout`/`MaxDuration` в `RunWatchdog` по монотонным часам от `startedAt`.

#### Scenario: Отклонение конкурентного двойного resumeDispatch

- **WHEN** два параллельных запроса вызывают `resumeDispatch` для одной и той же прерванной записи `coordinator_dispatch`
- **THEN** ровно один запрос атомарно записывает `resumed_by_dispatch_id`, а второй получает конфликт `409` без создания дублирующего воркера

#### Scenario: Fallback воркера при протухшей CLI-сессии и устойчивость watchdog к скачку NTP

- **WHEN** внешний CLI отклоняет флаг `--resume` из-за устаревшей сессии либо системные часы сдвигаются вперёд на 10 минут во время работы воркера
- **THEN** супервизор запускает чистую сессию в том же worktree с git-сводкой и фиксирует `session_resume_fallback` в `harness_event`, а `RunWatchdog` не генерирует ложный таймаут при скачке wall-clock времени

### Requirement: UsageAccumulator без двойного счёта и детерминированный отпечаток skills.SkillSHA256()

Компонент `coordinator` SHALL агрегировать токены и стоимость потоков `claude_jsonl`, `agy` и `codex_jsonl` через `UsageAccumulator`, используя финальный `result.usage` как authoritative итог без сложения с промежуточными событиями `assistant` и учитывая `cache_read_tokens` и `cache_creation_tokens`. Пакет `skills` SHALL предоставлять детерминированный `skills.SkillSHA256()` по отсортированным файлам `embed.FS`, записываемый в `run_telemetry` и `harness_event`.

#### Scenario: Исключение двойного подсчёта assistant и result в claude_jsonl

- **WHEN** поток `claude_jsonl` содержит три события `assistant` с промежуточным usage и финальное событие `result` с кумулятивным итогом токенов и `cache_read_tokens`
- **THEN** `UsageAccumulator` возвращает значения из `result` без двойного суммирования и привязывает запись `run_telemetry` к текущему `skills.SkillSHA256()` и `profile_id`

#### Scenario: Аварийный обрыв потока до события result

- **WHEN** дочерний CLI завершается по `SIGKILL` после двух событий `assistant` без финального события `result`
- **THEN** `UsageAccumulator` возвращает сумму уникальных промежуточных шагов без потери уже накопленной телеметрии

### Requirement: Двойная доказательная база (harness_event и blameless vrn agent friction) со скрытой сверкой и защитой Intervention Budget

Компоненты `desk` и `agent` SHALL вести append-only журнал объективных событий `harness_event` (миграция 022, запись только сервером/хуками) и принимать добровольные blameless-отчёты `vrn agent friction` в таблицу `harness_friction` (миграция 023). Сервер MUST выполнять внутреннюю сверку отчёта со статусом `corroborated`, `uncorroborated` или `contradicted`, **никогда не возвращать статус сверки актору `agent`**, исключать холостые/отклонённые запуски из знаменателя `Intervention Budget` (`10–18%`) и выпускать предложения улучшений только через карточку `harness_improvement` → L1-предложение оператора.

#### Scenario: Скрытие статуса corroboration_status от агента при подаче vrn agent friction

- **WHEN** агент отправляет `vrn agent friction` о ложной блокировке, а сервер при сверке с `harness_event` выставляет статус `contradicted` или `corroborated`
- **THEN** HTTP-ответ агенту содержит только `{id, recorded: true}` без `corroboration_status`, `corroborated_event_ids` и веса отчёта, а полный статус виден только оператору

#### Scenario: Защита знаменателя Intervention Budget и L1-граница для harness_improvement

- **WHEN** в проекте зафиксированы 10 холостых/отклонённых запусков и 2 содержательных завершённых цикла с 1 вмешательством оператора, а Шеф формирует карточку `harness_improvement`
- **THEN** знаменатель `Intervention Budget` равен 2 (а не 12), а карточка `harness_improvement` при одобрении оператором создаёт только L1-предложение и не может напрямую изменять `skills/` или хуки

### Requirement: Низкокардинальный Prometheus GET /metrics, когортная аналитика PG17 и OTel GenAI JSONL

Компонент `desk` SHALL экспортировать метрики на `GET /metrics` со строгим allowlist лейблов (`component`, `event_kind`, `status`, `profile_id`, `outcome`), запрещая высококардинальные лейблы (`task_id`, `run_id`, `worktree`, `path`, `branch`, `skill_sha`, `holder`), предоставлять когортную аналитику по `(skill_sha, profile_id)` в PostgreSQL 17 через `sqlc` и поддерживать опциональный локальный экспорт трасс в формате `OTel GenAI JSONL`.

#### Scenario: Отклонение высококардинальных лейблов в GET /metrics

- **WHEN** запрашивается `GET /metrics` после серии событий `harness_event` и запусков разных задач
- **THEN** вывод Prometheus содержит исключительно разрешённые низкокардинальные лейблы, а детализация по `skill_sha` и `task_id` доступна только через SQL-когорты PG17 и локальный `OTel GenAI JSONL`
