---
task: CTX-185
adrs: [ADR-0001, ADR-0006]
---
# Risk-stratified Review, Early Cutoff по contract_sha и trajectory-diagnostics в hook

## Why

1. Все изменения сейчас проходят одинаково тяжёлый маршрут ревью без явной оценки риска (мелкая правка документации и изменение миграций БД или хуков безопасности не различаются по профилю риска).
2. При каскадных зависимостях между частями (`inputs`) любая повторная подача upstream-части вызывает перепроверку downstream-частей, даже если внешний контракт (`contract_sha`) не изменился.
3. При зацикливании агента на повторяющихся правках одного файла или серии падающих команд `hook` не выдаёт диагностику траектории (`trajectory-diagnostics`) для самокоррекции.

## What Changes

- Добавить классификатор риска изменений (`internal/desk/risk.go`, `internal/desk/risk_test.go`): детерминированное определение уровня риска (`low` / `medium` / `high`) и маршрута ревью (`lightweight` / `standard` / `strict`) по затронутым путям и объёму изменений без ослабления обязательных L2/L4 решений.
- Добавить поддержку Early Cutoff по `contract_sha` в `internal/desk/recheck.go` (`internal/desk/recheck_test.go`): при неизменном `contract_sha` upstream-части не инициировать лишнюю каскадную перепроверку downstream-частей.
- Добавить трекер `TrajectoryDiagnostics` в `internal/hook/diagnostics.go` (`diagnostics_test.go`) и подключить его в `internal/hook/lifecycle.go` (`lifecycle_test.go`) для обнаружения циклов повторных правок/ошибок и выдачи лаконичных подсказок самокоррекции в `InjectContext`.

## Impact

Затронутые компоненты C4: `desk`, `agent`. Обратная совместимость: все существующие маршруты ревью, `recheck` без `contract_sha` и lifecycle-хуки сохраняют прежнее поведение.
