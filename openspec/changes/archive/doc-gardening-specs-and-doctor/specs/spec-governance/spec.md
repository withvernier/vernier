## ADDED Requirements

### Requirement: Консолидация базовых спецификаций и режим doctor -garden
Команда `vrn doctor -garden` SHALL выполнять read-only проверку свежести знаний: подсчитывать незаархивированные дельты в `openspec/changes/`, находить ADR в статусе `proposed` и выявлять пакеты `internal/*`, отсутствующие в `openspec/architecture.yaml`.

#### Scenario: Проверка свежести знаний через doctor -garden
- **WHEN** разработчик или агент запускает `vrn doctor -garden`
- **THEN** команда возвращает структурированный JSON-раздел `garden` со списками незаархивированных changes, proposed ADR и непокрытых пакетов
