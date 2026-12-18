## ADDED Requirements

### Requirement: Фиксация научных архитектурных решений ADR-0008..ADR-0012
Каталог `docs/adr/` SHALL содержать валидные записи `ADR-0008` — `ADR-0012` в статусе `proposed`, зарегистрированные в `docs/adr/README.md` и трассируемые через `vrn agent adr list` и `vrn agent arch trace`.

#### Scenario: Каталог OpenSpec валидирует и трассирует ADR-0008..ADR-0012
- **WHEN** разработчик или агент выполняет `vrn agent spec validate` и `vrn agent arch trace ADR-0008`..`ADR-0012`
- **THEN** все 5 ADR распознаются без ошибок и привязаны к действующим компонентам C4 и спецификациям
