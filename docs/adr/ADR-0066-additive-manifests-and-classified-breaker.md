---
status: proposed
affects_c4: [coordinator, desk-orchestration, gitcheck, merge]
capabilities: [coordinator-waves, worktree-git, work-review]
---

# ADR-0066: Аддитивные манифесты (`additive_manifests`) и классифицированный `FailFastBreaker`

> Развивает и уточняет [ADR-0021](ADR-0021-chief-coordinator-and-quarantined-intake.md), [ADR-0023](ADR-0023-crash-only-durability-telemetry-friction-and-research.md), [ADR-0035](ADR-0035-wave-conventions-and-dag-scheduling.md), [ADR-0038](ADR-0038-speculative-batch-bisection-and-blrd.md) и [ADR-0041](ADR-0041-structural-threeway-merge-mergiraf.md); сохраняет инварианты [ADR-0001](ADR-0001-git-and-decisions.md), [ADR-0003](ADR-0003-worktree-boundary.md) и [ADR-0033](ADR-0033-a0-oracle-and-escape-hatch.md).

## Контекст

При параллельном выполнении волн в Координаторе выявились два системных источника искусственных простоев флота:

1. **Ложные сериализации на общих манифестах зависимостей (`go.mod`, `go.sum`, `web/package.json`, `web/bun.lock`).**
   - Стандартное правило эксклюзивной блокировки `allowed_paths` (`ADR-0035`) трактует файлы манифестов и lock-файлы как обычный разделяемый код: если часть `R1` добавляет одну библиотеку в `web/package.json` + `web/bun.lock`, любая другая независимая задача, добавляющая другую библиотеку в те же манифесты, переходит в `schedule_path_conflict` и ждёт полного слияния первой задачи в `main`.
   - В действительности большинство изменений в `go.mod`/`web/package.json` являются **аддитивными** (добавление новой зависимости без удаления и без понижения версий существующих пакетов), а `go.sum` и `web/bun.lock` являются детерминированно пересчитываемыми артефактами.
2. **Недифференцированный `FailFastBreaker` ставит весь Координатор на жёсткую паузу при транзиентных сбоях и конфликтах планирования.**
   - Ранее `FailFastBreaker` (`internal/coordinator/watchdog.go`) передавал любую ошибку запуска в `sony/gobreaker/v2` одинаково. Два подряд транзиентных сбоя (`HTTP 504`, `HTTP 429`, `context deadline exceeded`, сетевой обрыв) или конфликты планирования (`schedule_path_conflict`, `unmet_dependencies`) переводили Координатор в `paused_by_breaker = true` до ручного вмешательства оператора.
   - При кратковременном всплеске нагрузки на `vrn-desk` или провайдера LLM это останавливало всю смену, хотя система могла восстановиться автоматически после короткого backoff.

## Решение

### 1. Классифицированный `FailFastBreaker`

В `internal/coordinator/watchdog.go` вводится детерминированная трёхклассовая классификация ошибок `FailureClass` (`ClassifyBreakerFailure`):

| Класс ошибки | Примеры сигналов | Реакция `FailFastBreaker` |
| --- | --- | --- |
| `dependency` | `schedule_path_conflict`, `path_conflict`, `dependency_due`, `unmet_dependencies`, `пересечение с`, `занят активным запуском`, `нет приёмки коммита` | Не увеличивает счётчик сбоев и не открывает breaker; учитывается только в диагностическом счётчике `DependencySkips`. |
| `transient` | `HTTP 504`, `HTTP 429`, `HTTP 502/503`, `rate limit`, `context deadline exceeded`, `connection refused/reset`, `i/o timeout`, `временная ошибка` | Не переводит Координатор в ручную `paused_by_breaker`; включает ограниченный экспоненциальный backoff (`TransientBaseBackoff` = 5с, `TransientMaxBackoff` = 60с) с автоматическим восстановлением по истечении окна `RetryAfter()` или при первом `RecordSuccess()`. |
| `code` | Ошибки сборки, падения тестов, ненулевой код выхода воркера (`exit status 1/2`), прочие детерминированные сбои | Передаётся в `gobreaker/v2`; после `Limit` подряд быстрых сбоев кода в окне `Window` переводит breaker в `StateOpen` и вызывает `OnTrip` (автопауза Координатора). |

Публичный контракт `RecordFailure(err) bool` сохраняет полную обратную совместимость, делегируя классификацию в `RecordClassifiedFailure(err)`.

### 2. Протокол `additive_manifests` и L4-реконсиляция

Для параллельного выполнения независимых частей, одновременно добавляющих зависимости в манифесты (`go.mod`, `go.sum`, `web/package.json`, `web/bun.lock`), фиксируется opt-in протокол `additive_manifests`:

1. **Декларация в политике репозитория (`.vernier/policy.yaml`):**
   - Репозиторий явно перечисляет допустимые пары `(manifest, lockfile)` и детерминированную команду реконсиляции:
     - Go: `go.mod` + `go.sum` -> `go mod tidy` (с проверкой `go vet ./...`);
     - Web/Bun: `web/package.json` + `web/bun.lock` -> `bun install --lockfile-only` (с проверкой `bun run typecheck`).
   - По умолчанию без явного opt-in действует прежнее строгое эксклюзивное правило `ADR-0035`.
2. **Ослабление блокировки на этапе планирования (`schedule`):**
   - Если две части пересекаются **исключительно** по путям из `additive_manifests`, планировщик помечает пересечение как `reconcilable_manifest_overlap` вместо жёсткого `schedule_path_conflict` и разрешает параллельный запуск воркеров в изолированных worktree.
   - Пересечение по любому исходному коду вне `additive_manifests` по-прежнему остаётся жёстким `schedule_path_conflict`.
3. **Fail-closed проверка аддитивности на `submit` и L4-реконсиляция перед слиянием:**
   - При слиянии второй и последующих веток на контуре `A4` (`internal/desk/merge`, `internal/gitcheck/merge`) выполняется бесконтактное 3-way слияние исходных файлов; для конфликтующих файлов `additive_manifests` проверяется структурный дифф манифеста:
     - **Чисто аддитивное добавление** (добавлены новые пакеты без удаления и без понижения версий, без смены мажорных версий общих зависимостей) -> выполняется структурное объединение секций зависимостей, детерминированная пересборка lock-файла и повторный запуск `A0`-проверок (`A0-as-Oracle`, `ADR-0033`) на объединённом дереве перед финальной записью коммита.
     - **Удаление, даунгрейд, конфликт версий одного и того же пакета или падение реконсиляции/A0** -> fail-closed остановка слияния с эскалацией оператору (`A2`/`A4`), без автомёржа и без скрытых правок.

## Последствия

- **Положительные:**
  - Кратковременные 504/429 от провайдеров и локальные конфликты планирования больше не ставят весь Координатор на ручную паузу; система сама выходит из backoff и продолжает смену.
  - Параллельные волны модернизации зависимостей (Go/Web) перестают сериализоваться из-за `go.mod`/`go.sum` и `web/package.json`/`web/bun.lock` при полном сохранении `A0-as-Oracle` и ручного гейта `A4`.
- **Ограничения и риски:**
  - Реконсиляция `additive_manifests` увеличивает длительность L4-слияния на время пересборки lock-файла и повторного прогона `A0`, поэтому применяется только при фактическом конфликте манифеста.
  - Классификация ошибок в `FailFastBreaker` намеренно консервативна: любая неизвестная ошибка относится к `FailureClassCode`, чтобы не пропустить реальную поломку воркеров.

## Проверка

- `vrn agent spec validate` — валидация структуры ADR-0066, C4-компонентов и OpenSpec-возможностей.
- `go test -race ./internal/coordinator/... -run 'Test.*Breaker|Test.*Watchdog'` — проверка `ClassifyBreakerFailure`, изоляции `FailureClassDependency`, экспоненциального backoff + авто-восстановления `FailureClassTransient` и срабатывания `OnTrip` на `FailureClassCode`.
- `go test -race ./internal/desk/orchestration/coordination -run 'Test.*Breaker|Test.*Watchdog'` — регрессионная проверка интеграции `DeskCoordinatorSupervisor` с `FailFastBreaker`.
