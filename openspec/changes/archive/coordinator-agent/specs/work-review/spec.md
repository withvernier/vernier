# work-review Delta Specification (coordinator-agent)

## ADDED Requirements

### Requirement: Структурированные Action Cards с Risk-Proportional Disclosure и дедупликацией

Ход Chief Coordinator SHALL сохранять рекомендации в `coordinator_action_card` строго в пределах закрытого набора типов (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`) с полями `priority`, `risk_level`, `dedupe_key`, `state_digest`, `rationale` и `proposed_action`. Сервер MUST отклонять карточки с сырыми процентами уверенности LLM, требовать непустой `foil` и проверяемые ссылки `rationale` для `risk_level = 'high'` и `escalation_l3`, а также поддерживать единственную `pending`-карточку на `dedupe_key`.

#### Scenario: Валидация high-risk карточки и дедупликация по dedupe_key

- **WHEN** Chief Coordinator возвращает карточку `escalation_l3` с `risk_level = 'high'` без поля `foil`, а затем исправленную карточку с тем же `dedupe_key` и обновлённым `state_digest`
- **THEN** карточка без `foil` отклоняется сервером, а при появлении валидного обновления по тому же `dedupe_key` предыдущая `pending`-карточка переводится в `superseded` с сохранением ровно одной активной записи

#### Scenario: Соблюдение Intervention Budget при потоке низкорисковых предложений

- **WHEN** скользящая доля эскалаций превышает порог `coordinator_settings.intervention_budget_pct` и поступает низкорисковая карточка приоритета `P2`
- **THEN** сервер сворачивает или откладывает публикацию низкорисковой карточки до смены `P0`/`P1`-события, не прерывая при этом немедленную доставку `P0`-карточек (`taint`, `breaker`, `operator_message`)

### Requirement: Операторское решение по Action Card с проверкой свежести state_digest и исполнением через Контур 3

Маршрут `POST /api/coordinator/cards/{id}/decide` SHALL принимать решения `accept`, `reject` и `edit` строго от актора `operator` (`403 Forbidden` для `agent` и `connector`) и сверять `expected_state_digest` с актуальным состоянием проекта (`409 Conflict` при расхождении). Принятые карточки исполнения (`dispatch_batch`, `recovery_action`) MUST маршрутизироваться в Контур 3 (`internal/schedule` MWIS + `DeskCoordinatorSupervisor`) без обхода `max_parallel`, `wave_budget`, `taint` и `FailFastBreaker`.

#### Scenario: Отказ на устаревшем state_digest и запрет для актора agent

- **WHEN** актор `agent` обращается к `POST /api/coordinator/cards/{id}/decide` либо оператор подтверждает карточку с устаревшим `expected_state_digest` после изменения плана/веток
- **THEN** запрос актора `agent` отклоняется с `403 Forbidden`, а устаревший `expected_state_digest` возвращает `409 Conflict` и переводит карточку в статус `expired` без запуска воркеров

#### Scenario: Перепроверка принятой dispatch_batch в Контуре 3 (MWIS и FailFastBreaker)

- **WHEN** оператор принимает карточку `dispatch_batch`, но между генерацией карточки и кликом один из путей занят другим запуском либо сработал `FailFastBreaker`
- **THEN** Контур 3 повторно прогоняет `schedule.Build` и проверку `FailFastBreaker`, блокируя конфликтующий запуск вместо слепого исполнения payload из LLM
