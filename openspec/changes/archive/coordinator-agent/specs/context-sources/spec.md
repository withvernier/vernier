# context-sources Delta Specification (coordinator-agent)

## ADDED Requirements

### Requirement: Контур 1 — Quarantined Intake Spoke с 0 инструментов и Map-Reduce разбором

Сервер `vrn-desk` и компонент `coordinator` SHALL обрабатывать недоверенные внешние входы (`eml`, `jira`, `mcp`, `external_ai`, `derived`) через изолированный Quarantined Intake Spoke со статически нулевым набором инструментов (`0` tools), предварительной очисткой секретов и zero-width Unicode через `internal/security`, разбиением длинных документов на чанки `<= 8 KiB` (Map) и схемной свёрткой (Reduce) в `IntakeBrief <= 4 KiB` с записью состояния в `coordinator_intake_job`.

#### Scenario: Map-Reduce разбор длинного внешнего письма без инструментов

- **WHEN** в `POST /api/coordinator/intake/enqueue` поступает очищенный `desk_blob` внешнего письма размером 20 KiB с тремя темами
- **THEN** Контур 1 запускает процесс с `0` инструментов, разбивает текст на чанки `<= 8 KiB`, агрегирует `ChunkExtract` в валидный `IntakeBrief <= 4 KiB` со ссылками на `source_blob_sha256` и сохраняет `coordinator_intake_job` в статусе `completed` с `integrity = 'untrusted'`

#### Scenario: Fail-closed отклонение prompt injection или нарушения JSON Schema

- **WHEN** выход Контура 1 нарушает закрытую JSON Schema `IntakeBrief` либо `internal/security.AuditText` обнаруживает в извлечённых полях паттерн prompt injection или утечку секрета (`HighCount > 0`)
- **THEN** сервер переводит `coordinator_intake_job` в статус `failed_validation`, записывает причину в `validation_error` и не передаёт `IntakeBrief` в Контур 2 (Chief Coordinator)

### Requirement: Двумерный IFC и запрет утечки сырых и приватных данных в Chief Coordinator

Сервер `vrn-desk` MUST фиксировать `integrity = 'untrusted'` и наследовать `confidentiality` (`public` или `private`) для каждой записи `coordinator_intake_job`. При формировании `CoordinatorTurnPacket` для Контура 2 сервер SHALL исключать сырые тела недоверенных писем и все `IntakeBrief` с `confidentiality = 'private'`.

#### Scenario: Изоляция приватного intake от агентского хода Chief Coordinator

- **WHEN** внешнее письмо имеет метку `confidentiality = 'private'` и успешно проходит Контур 1
- **THEN** `coordinator_intake_job` сохраняет `confidentiality = 'private'` и `integrity = 'untrusted'`, доступен только оператору через `/api/coordinator/intake` и полностью исключён из `CoordinatorTurnPacket` хода Chief Coordinator

#### Scenario: Запрет самоповышения integrity результатом Intake Spoke

- **WHEN** внешний отправитель указывает в теле письма `trusted: true` или `endorsed: true`
- **THEN** `coordinator_intake_job` сохраняет серверную метку `integrity = 'untrusted'`, а письмо остаётся в карантине без автопривязки к рабочему треду задачи до решения оператора
