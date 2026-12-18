# Проектирование: закрытие/отмена задач и счётчики шапки Почты

## Модель и сервер (`internal/desk`)
- В `internal/desk/migrations.go` после `provider.Up(ctx)` идемпотентно добавить колонки в `ctx_next.task`: `closed_status text`, `closed_reason text`, `superseded_by_task text`, `closed_at timestamptz`.
- В `internal/desk/work.go` добавить `case "close_task"`: валидировать `status` (`cancelled` | `superseded`), проверить отсутствие активных запусков (или автоматически закрыть открытые пустые `work_run`? Нет — требовать отсутствия активных запусков или останавливать? Безопаснее: отклонять, если есть активный `work_run` или уже `evidence_complete`), валидировать `superseded_by` (если задан — существующая другая задача), записать `closed_status`, `closed_reason`, `superseded_by_task`, `closed_at = now()`, записать системную заметку в ленту и инкрементировать `desk_meta.rev`.
- В `internal/desk/api.go`: `close_task` отсутствует в `agentAllowedActions` → для `X-VRN-Actor: agent` автоматически возвращается `403 Forbidden`.
- В `internal/desk/state.sql`: если `t.closed_status is not null`, то вычислять `state = t.closed_status` (`cancelled` / `superseded`), а также возвращать `closed_status`, `closed_reason`, `superseded_by` в JSON задачи; в `agentcli/client.go` / `brief` такие задачи не считаются открытыми (`needs_plan` / `in_progress`).

## Операторская CLI (`internal/agentcli/operator.go`)
- Команда `vrn close [-status cancelled|superseded] [-by VRN-N] [-reason TEXT] VRN-162 [VRN-163 ...]`: выполняется с актором `operator`, последовательно читает актуальный `rev` и вызывает `close_task` для каждой указанной задачи.

## Веб-интерфейс Почты (`web/src/`)
- В `web/src/sections.tsx`:
  - `groupTitle("tasks", row)`: группировать `cancelled` / `superseded` в «Закрытые» (рядом с «Завершены»), оставляя в «Открытые» только действительно активные задачи.
  - Бейдж вкладки «Задачи» показывает число открытых рабочих задач (исключая `evidence_complete`, `cancelled`, `superseded` и группы); бейдж вкладки «Предложения» показывает только `pending` предложения.
- В `web/src/inbox.tsx`: в карточке открытой задачи добавить операторское действие «Закрыть задачу» (выбор причины / опционального `VRN-N` дубликата -> `POST /api/action` `close_task`).
