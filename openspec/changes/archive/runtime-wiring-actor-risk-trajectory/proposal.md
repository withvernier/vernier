---
task: CTX-214
adrs: [ADR-0002, ADR-0006]
---
# Закрыть X-CTX-Actor на /api/zones и /api/sync/snapshot, подключить AssessRisk и TrajectoryTracker

## Why

По аудиту `main` найдены три критических разрыва в безопасности и живом рантайме: маршруты зон и снэпшота не проверяют `X-CTX-Actor: agent`, `AssessRisk` не вызывается в `GET /api/state`, а `TrajectoryTracker` не инициализируется в `internal/agentcli/hook.go`.

## What Changes

- Закрыть fail-closed проверку `X-CTX-Actor: agent` (`403 Forbidden`) на `GET /api/zones?zone=private`, `POST /api/zones` (`zone=confirmed`) и `GET /api/sync/snapshot`, а также скрыть `private`-записи из нефильтрованного `GET /api/zones` для агента.
- Вычислять `Risks` (`AssessRisk`) в `StateSnapshot` (`GET /api/state`) по затронутым путям задач и ревью.
- Подключить персистентный файловый `TrajectoryTracker` в `internal/agentcli/hook.go` и передать его в `hook.Config.Trajectory`.

## Impact

Затронутые компоненты C4: `desk`, `agent`. Обратная совместимость сохранена: поля в `StateSnapshot` аддитивны, ограничения актора касаются только заголовка `X-CTX-Actor: agent`.
