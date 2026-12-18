# Проектирование: Risk-stratified Review, Early Cutoff и trajectory-diagnostics

## Контекст

Три взаимно дополняющих механизма снижают шум и ускоряют цикл работы без потери гарантий качества: оценка риска диффа, раннее отсечение каскадных перепроверок (Build Systems à la Carte) и диагностика зацикливания траектории агента.

## Решения

1. **Risk-stratified Review (`internal/desk/risk.go`):**
   - `AssessRisk(paths []string, changedLines int) RiskProfile`:
     - `high` (`route: "strict"`): затрагивает миграции/схему (`*.sql`, `migrations.go`), безопасность (`internal/security/`, `internal/hook/`), `internal/gitcheck/`, `openspec/architecture.yaml`, более 10 файлов или более 500 строк.
     - `low` (`route: "lightweight"`, `lightweight_eligible: true`): только документация (`docs/`, `*.md`), тесты (`*_test.go`, `web/test/`), или локальные правки OpenSpec без кода и не более 5 файлов / 200 строк.
     - `medium` (`route: "standard"`): все остальные изменения кода.
   - Возвращает `Reasons` на русском языке с точным объяснением классификации.
2. **Early Cutoff по `contract_sha` (`internal/desk/recheck.go`):**
   - `inputSnapshot` и `canonicalInput` расширяются опциональным полем `ContractSHA string`.
   - Введена функция `ShouldCutoffRecheck(prev, curr []inputSnapshot) (cutoff bool, unchanged []string)`: если для каждой изменившейся по `RequestID`/`ArtifactRef` upstream-зависимости задан непустой `ContractSHA` и `prev.ContractSHA == curr.ContractSHA`, перепроверка отсекается (`early cutoff`), избегая лишнего каскада.
   - Когда `ContractSHA` пуст или отличается — действует прежнее строгое сравнение `inputSetDigest`.
3. **`trajectory-diagnostics` в `hook` (`internal/hook/diagnostics.go`, `internal/hook/lifecycle.go`):**
   - `TrajectoryTracker` (состояние в JSON-файле рядом с `coedit`) хранит скользящее окно последних событий (`post_tool`, `pre_tool` deny).
   - Выявляет паттерны:
     - `edit-thrashing`: >= 4 последовательных правок одного и того же файла в окне без смены фокуса.
     - `denied-loop`: >= 3 последовательных блокировок `pre_tool`.
   - При срабатывании возвращает лаконичную рекомендацию в `LifecycleResult.InjectContext` (диагностика не блокирует допустимые инструменты).

## Риски и компромиссы

- `TrajectoryTracker` работает строго локально и best-effort (ошибка чтения/записи файла состояния не ломает хук).
- Облегчённый маршрут `lightweight` является подсказкой и метаданными маршрутизации, не обходя L2/L4 подтверждение разработчика.
