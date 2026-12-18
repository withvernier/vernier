# Проектирование

1. **Граница `X-CTX-Actor` (`internal/desk/api.go`)**:
   - В `contextZonesListInput`, `contextZoneUpsertInput`, `syncSnapshotInput` добавить заголовок `Actor string` (`header:"X-CTX-Actor"`).
   - Для `isAgentActor(in.Actor)`:
     - `GET /api/zones?zone=private` -> `403 Forbidden`; без фильтра `zone` для агента скрываются записи зоны `private`.
     - `POST /api/zones` с `zone == "confirmed"` -> `403 Forbidden` (агент может писать только `derived` и `private` черновики, но не подтверждать знания).
     - `GET /api/sync/snapshot` -> `403 Forbidden` (экспорт командного снимка доступен только оператору).
2. **Подключение `AssessRisk` (`internal/desk/risk.go`, `internal/desk/api.go`)**:
   - Добавить `Risks map[string]RiskProfile` (ключ `"task:<id>"` / `"review:<id>"`) в `StateSnapshot`.
   - Вычислять `computeRisks(state)` по путям частей активных планов/ревью и детерминированно возвращать `RiskTier` (`low`/`medium`/`high`) и `ReviewRoute` (`lightweight`/`standard`/`strict`).
3. **Подключение `TrajectoryTracker` (`internal/agentcli/hook.go`)**:
   - Создать файловый store траектории сессии в каталоге временного состояния репозитория/раннера (`ctx-trajectory-<hash>.json`) с загрузкой до `hook.HandleEvent` и атомарным сохранением после, передавая `Trajectory` в `hook.Config`.
   - Детекция `edit_thrashing` и `denied_loop` начинает реально срабатывать между вызовами `ctx hook`.
