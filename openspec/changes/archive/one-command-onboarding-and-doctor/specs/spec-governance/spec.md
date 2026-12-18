## ADDED Requirements

### Requirement: Оценка готовности brownfield-репозитория через ctx-agent doctor -brownfield

Команда `ctx-agent doctor -brownfield` SHALL выполнять read-only обследование существующего репозитория, проверять наличие каталога OpenSpec, ADR и карты C4 `openspec/architecture.yaml` и возвращать список конкретных шагов подключения без изменения исходных файлов.

#### Scenario: Обследование brownfield-репозитория без OpenSpec

- **WHEN** разработчик запускает `ctx-agent doctor -brownfield` в существующем репозитории с исходным кодом, где каталог `openspec/` ещё не создан
- **THEN** команда возвращает секцию `brownfield` со списком обнаруженных директорий кода, отсутствующих артефактов OpenSpec/C4 и рекомендаций по безопасному подключению без создания файлов

#### Scenario: Обследование репозитория с действующим каталогом OpenSpec

- **WHEN** разработчик запускает `ctx-agent doctor -brownfield` в репозитории с валидными `openspec/architecture.yaml`, спецификациями и ADR
- **THEN** команда подтверждает готовность контрактов OpenSpec/C4 и не сообщает о ложных пробелах онбординга
