---
status: accepted
affects_c4: [agent, desk, desk-transaction, gitcheck, security]
capabilities: [worktree-git, agent-inbox, work-review]
---
# ADR-0006: Контур хуков безопасности, AST-guard и разделение операторского ctx и агентского ctx agent

> **Уточнение (ADR-0017, ADR-0018, ADR-0022 и ADR-0029):** названия `ctx` и `ctx agent` заменены на `vrn` и `vrn agent`, а `ctx-agent` удалён в пользу `vrn-agent` ([ADR-0018](ADR-0018-vernier-rebrand.md)); цикл хуков расширен до 7 событий (`+pre_commit`, `+pre_push` в [ADR-0017](ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)); AST-guard (`internal/gitcheck/testguard/`) расширен до 5 языков (`+Java`, `+Swift` в [ADR-0022](ADR-0022-polyglot-treesitter-analysis-and-ui-c4.md)); гейт `L3` переименован в `A3` ([ADR-0029](ADR-0029-control-level-and-a0-a4-gates.md)).

## Контекст

По мере роста числа параллельных агентов (`agy`, `codex`) одной добровольной проверки `check-write` недостаточно: агент может запустить разрушительную shell-команду, случайно записать секрет, обойти границы рабочей копии или ослабить тесты (`t.Skip`, удаление ассертов) перед сдачей. При этом операторские команды (установка хуков, диагностика, управление окружением) и непривилегированный интерфейс агента не должны смешиваться в одном контракте.

## Решение

1. **Разделение CLI (`ctx` vs `ctx agent`):** операторские команды (`init`, `setup`, `doctor`, `hook`, `worktree audit`) выделяются в верхнеуровневый CLI `ctx`, а агент взаимодействует с проектом через непривилегированную ветку `ctx agent` (с сохранением совместимого `ctx-agent`).
2. **Пятисобытийный цикл хуков (`ctx hook`):** внешний harness (`agy` / `codex`) вызывает хук на событиях `session_start`, `before_turn`, `pre_tool`, `post_tool`, `stop`.
3. **PreToolUse и защита данных:** shell-токенизатор и read-only классификатор проверяют команды до исполнения; единый детектор `gitleaks/v8` и IFC taint tracking предотвращают утечку секретов и закрытых данных; `check-write` сверяет активный запуск, часть, пути и L3.
4. **Stop-gate и AST-guard:** `co-edit tracker` отслеживает изменённые файлы, а `gotreesitter` AST-guard (Go, TS/TSX/JS, Python) блокирует ослабление тестов до явного L3 waiver владельца.

## Альтернативы

- Полагаться только на инструкции в системном промпте и ревью человека — не защищает от обхода политик и создаёт когнитивную перегрузку при ревью.
- Держать отдельный фоновый демон со сложным протоколом — увеличивает число процессов и точек отказа на рабочей станции.

## Последствия

- Контроль границ, секретов и качества тестов выполняется механически до коммита и сдачи (`submit`).
- Хуки зависят от корректной настройки внешнего harness (`ctx init`, `ctx setup`, проверка через `ctx doctor`).

## Реализация и проверка

- [Точка входа `vrn`](../../cmd/vrn/main.go) передаёт агентские команды [клиенту](../../internal/agentcli). [TestCtxAgentAndAliasRejectOperatorCommands](../../cmd/vrn/main_test.go) проверяет отказ для операторских команд в `vrn agent` и `vrn-agent`.
- [Движок хуков и PreToolUse](../../internal/hook) и [AST-guard](../../internal/gitcheck/testguard.go).
- Из корня репозитория выполните `go test ./internal/hook/... ./internal/gitcheck/... ./cmd/vrn/...`.
