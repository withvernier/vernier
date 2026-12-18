## ADDED Requirements

### Requirement: Классификация риска ревью, Early Cutoff по contract_sha и trajectory-diagnostics

Система SHALL классифицировать изменения по уровню риска (`low` / `medium` / `high`) с детерминированным маршрутом ревью (`lightweight` / `standard` / `strict`), поддерживать Early Cutoff каскадных перепроверок при совпадении непустого `contract_sha` upstream-части и выдавать `trajectory-diagnostics` в `hook` при зацикливании правок или повторных блокировках.

#### Scenario: Early Cutoff предотвращает лишний recheck при неизменном contract_sha

- **WHEN** upstream-часть получает новую принятую версию с новым `request_id`/`artifact_ref`, но с тем же непустым `contract_sha`
- **THEN** `ShouldCutoffRecheck` возвращает `true` и не открывает избыточную перепроверку downstream-части

#### Scenario: Trajectory diagnostics обнаруживает зацикливание правок

- **WHEN** агент в рамках одной сессии редактирует один и тот же файл 4 раза подряд
- **THEN** `hook` добавляет диагностическую подсказку в `InjectContext` без блокировки разрешённых операций
